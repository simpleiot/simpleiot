package client

import (
	"fmt"
	"log"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
)

// pointLinkRecheckDelay groups the edge changes of one edit to the tree, such
// as an import, into one check of a link's source and destination.
const pointLinkRecheckDelay = 100 * time.Millisecond

// PointLink represents the config of a pointLink node, which copies points
// from one node to another, or writes a value calculated from several
type PointLink struct {
	ID          string `node:"id"`
	Parent      string `node:"parent"`
	Description string `point:"description"`
	Disabled    bool   `point:"disabled"`
	Error       string `point:"error"`
	// NodeID is the source node
	NodeID string `point:"nodeID"`
	// PointType is the type to copy
	PointType string `point:"pointType"`
	// PointKey lists the keys to copy; empty copies every key
	PointKey []string `point:"pointKey"`
	// DestNodeID is the destination node
	DestNodeID string `point:"destNodeID"`
	// DestPointType and DestPointKey rename the copy; empty keeps the
	// source's type and key
	DestPointType string `point:"destPointType"`
	DestPointKey  string `point:"destPointKey"`
	// SendOnStart also sends the source's current values when the link
	// starts
	SendOnStart bool `point:"sendOnStart"`

	// Expression makes the link write a value calculated from its inputs,
	// in place of copying points; see point-link-calc.go
	Expression string `point:"expression"`
	// MinInterval is the shortest time in seconds between two results
	MinInterval float64          `point:"minInterval"`
	Inputs      []PointLinkInput `child:"pointLinkInput"`
}

// keys returns the source keys to copy, leaving out blank entries, which a
// list edited in the UI can hold. Empty means every key.
func (l PointLink) keys() []string {
	var ret []string
	seen := map[string]bool{}
	for _, k := range l.PointKey {
		if k != "" && !seen[k] {
			seen[k] = true
			ret = append(ret, k)
		}
	}
	return ret
}

// destType is the type the copies are written with
func (l PointLink) destType() string {
	if l.DestPointType != "" {
		return l.DestPointType
	}
	return l.PointType
}

// validate checks everything about the configuration that does not depend on
// the tree
func (l PointLink) validate() error {
	if l.NodeID == "" {
		return fmt.Errorf("source node must be set")
	}
	if l.DestNodeID == "" {
		return fmt.Errorf("destination node must be set")
	}
	if l.PointType == "" {
		return fmt.Errorf("point type must be set")
	}

	keys := l.keys()

	// all of these become part of a subject
	check := []struct{ what, val string }{
		{"point type", l.PointType},
		{"destination point type", l.destType()},
	}
	for _, k := range keys {
		check = append(check, struct{ what, val string }{"point key", k})
	}
	if l.DestPointKey != "" {
		check = append(check, struct{ what, val string }{"destination point key", l.DestPointKey})
	}
	for _, c := range check {
		if err := data.CheckSubjectToken(c.what, c.val); err != nil {
			return err
		}
	}

	// a credential is left out of what users and exports see by its type,
	// so copying it to another type would reveal it
	if data.IsSecretPointType(l.PointType) {
		return fmt.Errorf("point type %v holds a credential and cannot be copied", l.PointType)
	}

	if l.DestPointKey != "" && len(keys) != 1 {
		return fmt.Errorf("a destination key needs exactly one source key")
	}

	if l.NodeID == l.DestNodeID && l.destType() == l.PointType &&
		(l.DestPointKey == "" || l.DestPointKey == keys[0]) {
		return fmt.Errorf("source and destination are the same point")
	}

	return nil
}

// pointLinkMsg is a point received from the source, tagged with the run it
// belongs to so that one left over from an earlier configuration is dropped
type pointLinkMsg struct {
	run int
	// input is the index of the input it is for, when the link calculates
	input  int
	points data.Points
}

// PointLinkClient copies points from one node to another
type PointLinkClient struct {
	nc            *nats.Conn
	config        PointLink
	stop          chan struct{}
	newPoints     chan NewPoints
	newEdgePoints chan NewPoints
	source        chan pointLinkMsg

	// subs deliver the points being copied; empty when the link is not
	// copying
	subs []*nats.Subscription
	// run counts the times copying was started
	run int
	// sentAtStart holds the time of each value sendOnStart sent, by key, so
	// a value that also arrives on the subscription is sent once
	sentAtStart map[string]time.Time
	// calc is set while the link calculates
	calc *linkCalc
	// originIsLink remembers which origins are point links
	originIsLink map[string]bool
}

// NewPointLinkClient is the constructor for point link clients
func NewPointLinkClient(nc *nats.Conn, config PointLink) Client {
	return &PointLinkClient{
		nc:            nc,
		config:        config,
		stop:          make(chan struct{}),
		newPoints:     make(chan NewPoints),
		newEdgePoints: make(chan NewPoints),
		source:        make(chan pointLinkMsg),
		originIsLink:  make(map[string]bool),
	}
}

// Run the main logic for this client and blocks until stopped
func (c *PointLinkClient) Run() error {
	// The tree decides whether the link may reach its source and
	// destination, so look again whenever an edge is added or deleted. Edge
	// points reach the top as up.root.<node>.<parent>.<type>.<key>.
	treeChanged := make(chan struct{}, 1)
	treeSub, err := c.nc.Subscribe("up.root.*.*."+data.PointTypeTombstone+".*", func(_ *nats.Msg) {
		select {
		case treeChanged <- struct{}{}:
		default:
		}
	})
	if err != nil {
		return fmt.Errorf("point link: error subscribing to tree changes: %w", err)
	}
	defer func() { _ = treeSub.Unsubscribe() }()

	recheck := time.NewTimer(time.Hour)
	recheck.Stop()
	defer recheck.Stop()
	pending := false

	c.start()
	defer c.unsubscribe()

	for {
		select {
		case <-c.stop:
			return nil

		case m := <-c.source:
			switch {
			case m.run != c.run:
			case c.calc != nil:
				c.calcInput(m.input, m.points)
			default:
				c.copyLive(m.points)
			}

		case <-c.calcTimer():
			c.runCalc()

		case <-treeChanged:
			// not restarted while pending, so steady changes cannot put
			// the check off
			if !pending {
				pending = true
				recheck.Reset(pointLinkRecheckDelay)
			}

		case <-recheck.C:
			pending = false
			c.checkTree()

		case pts := <-c.newPoints:
			if !c.holds(pts.ID) {
				break
			}
			if err := data.MergePoints(pts.ID, pts.Points, &c.config); err != nil {
				log.Println("Point link: error merging new points:", err)
			}

			restart := false
			for _, p := range pts.Points {
				switch p.Type {
				case data.PointTypeNodeID, data.PointTypePointType,
					data.PointTypePointKey, data.PointTypeDestNodeID,
					data.PointTypeDestPointType, data.PointTypeDestPointKey,
					data.PointTypeExpression, data.PointTypeMinInterval,
					data.PointTypeName, data.PointTypeMaxAge,
					data.PointTypeDisabled:
					restart = true
				}
			}
			if restart {
				c.start()
			}

		case pts := <-c.newEdgePoints:
			if !c.holds(pts.ID) {
				break
			}
			if err := data.MergeEdgePoints(pts.ID, pts.Parent, pts.Points, &c.config); err != nil {
				log.Println("Point link: error merging new edge points:", err)
			}
		}
	}
}

// holds reports whether a node is the link or one of its inputs
func (c *PointLinkClient) holds(id string) bool {
	if id == c.config.ID {
		return true
	}
	for _, in := range c.config.Inputs {
		if in.ID == id {
			return true
		}
	}
	return false
}

// check returns why the link may not copy with its current configuration, nil
// when it may
func (c *PointLinkClient) check() error {
	// Every node comes from a point and the client has full access. Without
	// a check on the source, a link could show its user a node that user
	// cannot reach.
	if c.config.calculates() {
		if _, err := c.config.validateCalc(); err != nil {
			return err
		}
		for _, in := range c.config.Inputs {
			err := checkScope(c.nc, c.config.ID, c.config.Parent, in.NodeID)
			if err != nil {
				return fmt.Errorf("input %v refused: %w", in.Name, err)
			}
		}
	} else {
		if err := c.config.validate(); err != nil {
			return err
		}
		err := checkScope(c.nc, c.config.ID, c.config.Parent, c.config.NodeID)
		if err != nil {
			return fmt.Errorf("source refused: %w", err)
		}
	}

	err := checkWriteTarget(c.nc, c.config.ID, c.config.Parent, c.config.DestNodeID)
	if err != nil {
		return fmt.Errorf("destination refused: %w", err)
	}

	return nil
}

// checkTree stops a link whose source or destination has moved out of reach,
// and starts one whose nodes have come within it
func (c *PointLinkClient) checkTree() {
	if c.config.Disabled {
		return
	}

	err := c.check()
	switch {
	case err != nil:
		c.unsubscribe()
		c.setError(err.Error())
	case len(c.subs) == 0:
		c.start()
	}
}

// start begins copying with the current configuration, replacing whatever was
// running before
func (c *PointLinkClient) start() {
	c.unsubscribe()

	if c.config.Disabled {
		c.setError("")
		return
	}

	if err := c.check(); err != nil {
		c.setError(err.Error())
		return
	}

	if c.config.calculates() {
		if err := c.startCalc(); err != nil {
			c.unsubscribe()
			c.setError(err.Error())
		}
		return
	}

	if err := c.subscribe(); err != nil {
		c.unsubscribe()
		c.setError(err.Error())
		return
	}

	c.setError("")

	// read after subscribing, so no value falls between the two
	if c.config.SendOnStart {
		c.sendCurrent()
	}
}

// subscribe listens to the points being copied
func (c *PointLinkClient) subscribe() error {
	keys := c.config.keys()
	if len(keys) == 0 {
		keys = []string{"*"}
	}

	for _, k := range keys {
		if err := c.listen(c.config.NodeID, c.config.PointType, k, 0); err != nil {
			return err
		}
	}

	return nil
}

// listen subscribes to one point, or to every key of a type with key "*", on
// the subject the store publishes accepted points of a node on. NATS does the
// filtering, so a link costs nothing for the points it does not use.
func (c *PointLinkClient) listen(nodeID, typ, key string, input int) error {
	run := c.run
	subject := fmt.Sprintf("up.%v.%v.%v.%v", nodeID, nodeID, typ, key)

	sub, err := c.nc.Subscribe(subject, func(msg *nats.Msg) {
		points, err := data.DecodePoints(msg.Data)
		if err != nil {
			log.Println("Point link: error decoding points:", err)
			return
		}
		select {
		case c.source <- pointLinkMsg{run, input, points}:
		case <-c.stop:
		}
	})
	if err != nil {
		return fmt.Errorf("error subscribing to source: %w", err)
	}
	c.subs = append(c.subs, sub)

	return nil
}

// unsubscribe stops copying. Points already on their way are dropped by
// their run number.
func (c *PointLinkClient) unsubscribe() {
	for _, s := range c.subs {
		if err := s.Unsubscribe(); err != nil {
			log.Println("Point link: error unsubscribing:", err)
		}
	}
	c.subs = nil
	c.run++
	c.sentAtStart = nil
	if c.calc != nil {
		c.calc.timer.Stop()
		c.calc = nil
	}
}

// sendCurrent sends the source's current values once, with the times they
// were written
func (c *PointLinkClient) sendCurrent() {
	nodes, err := GetNodes(c.nc, "all", c.config.NodeID, "", false)
	if err != nil || len(nodes) == 0 {
		log.Printf("Point link %v: error reading source: %v", c.config.Description, err)
		return
	}

	want := map[string]bool{}
	for _, k := range c.config.keys() {
		want[k] = true
	}

	c.sentAtStart = map[string]time.Time{}
	for _, p := range nodes[0].Points {
		if p.Type != c.config.PointType || p.Tombstone%2 == 1 ||
			(len(want) > 0 && !want[p.Key]) {
			continue
		}
		if c.copy(p) {
			c.sentAtStart[p.Key] = p.Time
		}
	}
}

// copyLive copies points that just arrived at the source
func (c *PointLinkClient) copyLive(points data.Points) {
	for _, p := range points {
		if t, ok := c.sentAtStart[p.Key]; ok {
			if !p.Time.After(t) {
				continue
			}
			delete(c.sentAtStart, p.Key)
		}
		c.copy(p)
	}
}

// copy writes one source point to the destination and reports whether it did.
// The time is kept, so the destination can tell how old the value is.
func (c *PointLinkClient) copy(p data.Point) bool {
	if c.fromLink(p) {
		return false
	}

	p.Type = c.config.destType()
	if c.config.DestPointKey != "" {
		p.Key = c.config.DestPointKey
	}
	p.Origin = c.config.ID

	if err := c.send(p); err != nil {
		log.Printf("Point link %v: error sending point: %v", c.config.Description, err)
		return false
	}

	return true
}

// send writes a point to the destination as a sample, so a policy there may
// limit what is stored
func (c *PointLinkClient) send(p data.Point) error {
	return SendNodePointsPolicy(c.nc, c.config.DestNodeID, data.PointValueRecordSample,
		data.Points{p}, false)
}

// fromLink reports whether a link wrote a point, or whether that could not be
// found out, in which case it is not used either
func (c *PointLinkClient) fromLink(p data.Point) bool {
	is, err := c.isFromLink(p.Origin)
	if err != nil {
		log.Printf("Point link %v: point not used, error looking up its origin: %v",
			c.config.Description, err)
		return true
	}
	return is
}

// isFromLink reports whether an origin is a point link. A link does not copy
// what a link wrote, so links cannot form a loop. The answer is kept, since a
// node's type does not change.
func (c *PointLinkClient) isFromLink(origin string) (bool, error) {
	if origin == "" {
		return false, nil
	}
	if origin == c.config.ID {
		return true, nil
	}
	if is, ok := c.originIsLink[origin]; ok {
		return is, nil
	}

	// an origin need not be a node ID ("import", for one), and one that
	// cannot be a node ID cannot be looked up
	is := false
	if data.CheckSubjectToken("origin", origin) == nil {
		// deleted nodes count: the points a deleted link wrote remain
		nodes, err := GetNodes(c.nc, "all", origin, "", true)
		if err != nil {
			return false, err
		}
		is = len(nodes) > 0 && nodes[0].Type == data.NodeTypePointLink
	}

	c.originIsLink[origin] = is
	return is, nil
}

// setError writes the node's error point when it changes
func (c *PointLinkClient) setError(errS string) {
	if c.config.Error == errS {
		return
	}

	if errS != "" {
		log.Printf("Point link %v: %v", c.config.Description, errS)
	}

	p := data.NewPointString(data.PointTypeError, "", errS)
	if err := SendNodePoint(c.nc, c.config.ID, p, false); err != nil {
		log.Println("Point link: error sending error point:", err)
		return
	}

	c.config.Error = errS
}

// Stop sends a signal to the Run function to exit
func (c *PointLinkClient) Stop(_ error) {
	close(c.stop)
}

// Points is called by the Manager when new points for this
// node are received.
func (c *PointLinkClient) Points(nodeID string, points []data.Point) {
	c.newPoints <- NewPoints{nodeID, "", points}
}

// EdgePoints is called by the Manager when new edge points for this
// node are received.
func (c *PointLinkClient) EdgePoints(nodeID, parentID string, points []data.Point) {
	c.newEdgePoints <- NewPoints{nodeID, parentID, points}
}
