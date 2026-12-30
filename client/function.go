package client

import (
	"errors"
	"fmt"
	"log"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/script"
)

const (
	// functionSettleDelay groups the points of one edit, or the edges of one
	// change to the tree, into one restart or check
	functionSettleDelay = 100 * time.Millisecond

	// functionMinInterval is the shortest time between two runs. It bounds
	// the work of a loop that findFunctionLoop cannot see, such as one
	// through a rule.
	functionMinInterval = 10 * time.Millisecond

	// functionMaxKeys bounds how many points one output can write
	functionMaxKeys = 1000
)

// Function represents the config of a function node, which runs a script that
// sets named outputs from named inputs. The maps are keyed by the name of the
// input or output.
type Function struct {
	ID          string  `node:"id"`
	Parent      string  `node:"parent"`
	Description string  `point:"description"`
	Disabled    bool    `point:"disabled"`
	Error       string  `point:"error"`
	Script      string  `point:"script"`
	Period      float64 `point:"period"`
	MinInterval float64 `point:"minInterval"`

	InputNode     map[string]string  `point:"inputNode"`
	InputType     map[string]string  `point:"inputType"`
	InputKey      map[string]string  `point:"inputKey"`
	InputMaxAge   map[string]float64 `point:"inputMaxAge"`
	InputOptional map[string]bool    `point:"inputOptional"`
	// InputValue and OutputInitial can hold text as well, which the client
	// reads from the points
	InputValue map[string]float64 `point:"inputValue"`

	OutputNode    map[string]string  `point:"outputNode"`
	OutputType    map[string]string  `point:"outputType"`
	OutputKey     map[string]string  `point:"outputKey"`
	OutputInitial map[string]float64 `point:"outputInitial"`
	OutputSetting map[string]bool    `point:"outputSetting"`
	OutputRepeat  map[string]bool    `point:"outputRepeat"`
	Units         map[string]string  `point:"units"`
}

// functionConfigTypes are the point types that configure a function: those of
// its config struct, so a setting is covered when it is added there
var functionConfigTypes = func() map[string]bool {
	ret := map[string]bool{}
	t := reflect.TypeFor[Function]()
	for i := range t.NumField() {
		if typ := t.Field(i).Tag.Get("point"); typ != "" {
			ret[typ] = true
		}
	}
	return ret
}()

// decodeFunction returns the config in a function node
func decodeFunction(ne data.NodeEdge) (Function, error) {
	var f Function
	err := data.Decode(data.NodeEdgeChildren{NodeEdge: ne}, &f)
	return f, err
}

// functionOutputs returns the point types that hold the outputs of a node, nil
// when it is not a function
func functionOutputs(ne data.NodeEdge) map[string]bool {
	if ne.Type != data.NodeTypeFunction {
		return nil
	}
	ret := map[string]bool{}
	for _, p := range ne.Points {
		if p.Type == data.PointTypeOutputNode && p.Tombstone%2 == 0 && checkOutputName(p.Key) == nil {
			ret[p.Key] = true
		}
	}
	return ret
}

// checkOutputName returns an error if an output cannot have a name. It becomes
// a point type on the function, so it cannot be one that already means
// something there.
func checkOutputName(name string) error {
	if err := script.CheckName(name); err != nil {
		return err
	}
	if functionConfigTypes[name] || nodeReservedTypes[name] || data.IsSecretPointType(name) ||
		name == data.PointTypeFunctionState {
		return fmt.Errorf("%v is a point that nodes use, so it cannot be the name of an output", name)
	}
	return nil
}

// mapText returns a setting of an input or output, or def when it is blank
func mapText(m map[string]string, name, def string) string {
	if v := strings.TrimSpace(m[name]); v != "" {
		return v
	}
	return def
}

func sortedKeys[T any](m map[string]T) []string {
	ret := make([]string, 0, len(m))
	for k := range m {
		ret = append(ret, k)
	}
	sort.Strings(ret)
	return ret
}

// sendsTo returns the node an output is sent to, "" when it stays on the
// function
func (f Function) sendsTo(output string) string {
	if n := mapText(f.OutputNode, output, ""); n != data.PointValueSelf {
		return n
	}
	return ""
}

// validate checks everything about the configuration that does not depend on
// the tree, and returns the script ready to run
func (f Function) validate() (*script.Program, error) {
	if strings.TrimSpace(f.Script) == "" {
		return nil, errors.New("there is no script")
	}

	inputs := sortedKeys(f.InputNode)
	for _, n := range sortedKeys(f.InputValue) {
		if _, ok := f.InputNode[n]; ok {
			return nil, fmt.Errorf("input %v has both a node and a value", n)
		}
		inputs = append(inputs, n)
	}
	for _, n := range sortedKeys(f.InputNode) {
		if err := f.validateInput(n); err != nil {
			return nil, fmt.Errorf("input %v: %w", n, err)
		}
	}

	var outputs []script.Output
	targets := map[string]string{}
	for _, n := range sortedKeys(f.OutputNode) {
		if err := checkOutputName(n); err != nil {
			return nil, fmt.Errorf("output: %w", err)
		}
		if err := f.validateOutput(n); err != nil {
			return nil, fmt.Errorf("output %v: %w", n, err)
		}
		if node := f.sendsTo(n); node != "" {
			t := node + "." + mapText(f.OutputType, n, data.PointTypeValue) + "." + mapText(f.OutputKey, n, "0")
			if other, ok := targets[t]; ok {
				return nil, fmt.Errorf("outputs %v and %v are sent to the same point", other, n)
			}
			targets[t] = n
		}
		outputs = append(outputs, script.Output{Name: n})
	}
	if len(outputs) == 0 {
		return nil, errors.New("there are no outputs")
	}

	if err := f.checkDeclared(); err != nil {
		return nil, err
	}
	return script.Compile(f.Script, inputs, outputs)
}

func (f Function) validateInput(n string) error {
	node := mapText(f.InputNode, n, "")
	switch node {
	case "":
		return errors.New("node must be set")
	case f.ID, data.PointValueSelf:
		return errors.New("a function cannot read its own points; use out.name for an output, " +
			"or an input that is a value")
	}
	typ := mapText(f.InputType, n, data.PointTypeValue)
	if err := data.CheckSubjectToken("point type", typ); err != nil {
		return err
	}
	// a credential is left out of what users and exports see by its type,
	// so copying it to another type would reveal it
	if data.IsSecretPointType(typ) {
		return fmt.Errorf("point type %v holds a credential and cannot be read", typ)
	}
	if key := mapText(f.InputKey, n, "0"); key != data.PointValueAllKeys {
		return data.CheckSubjectToken("point key", key)
	}
	return nil
}

func (f Function) validateOutput(n string) error {
	switch mapText(f.OutputNode, n, "") {
	case "":
		return errors.New("node must be set; use self to keep it on the function")
	case f.ID:
		return errors.New("use self to keep an output on the function")
	}
	if err := data.CheckSubjectToken("point type", mapText(f.OutputType, n, data.PointTypeValue)); err != nil {
		return err
	}
	return data.CheckSubjectToken("point key", mapText(f.OutputKey, n, "0"))
}

// checkDeclared reports a setting for an input or output that does not exist,
// which is most likely a misspelled name
func (f Function) checkDeclared() error {
	check := func(what, typ string, names []string, declared func(string) bool) error {
		for _, n := range names {
			if !declared(n) {
				return fmt.Errorf("%v is set for %v, which is not an %v", typ, n, what)
			}
		}
		return nil
	}
	input := func(n string) bool { _, ok := f.InputNode[n]; return ok }
	output := func(n string) bool { _, ok := f.OutputNode[n]; return ok }

	return errors.Join(
		check("input", data.PointTypeInputType, sortedKeys(f.InputType), input),
		check("input", data.PointTypeInputKey, sortedKeys(f.InputKey), input),
		check("input", data.PointTypeInputMaxAge, sortedKeys(f.InputMaxAge), input),
		check("input", data.PointTypeInputOptional, sortedKeys(f.InputOptional), input),
		check("output", data.PointTypeOutputType, sortedKeys(f.OutputType), output),
		check("output", data.PointTypeOutputKey, sortedKeys(f.OutputKey), output),
		check("output", data.PointTypeOutputInitial, sortedKeys(f.OutputInitial), output),
		check("output", data.PointTypeOutputSetting, sortedKeys(f.OutputSetting), output),
		check("output", data.PointTypeOutputRepeat, sortedKeys(f.OutputRepeat), output),
		check("output", data.PointTypeUnits, sortedKeys(f.Units), output),
	)
}

// functionSample is the current value of one key of an input
type functionSample struct {
	point data.Point
	// seen is what the age is measured from: when the point arrived, or its
	// own time for one that was read at the start
	seen time.Time
}

// functionInput is the state of an input that is read from a node
type functionInput struct {
	name     string
	set      bool
	optional bool
	maxAge   time.Duration
	samples  map[string]functionSample
}

// tooOld reports whether a sample is over the age limit
func (in *functionInput) tooOld(s functionSample, now time.Time) bool {
	return in.maxAge > 0 && !now.Before(s.seen.Add(in.maxAge))
}

// value returns the input as the script gets it, or why there is no value
func (in *functionInput) value(now time.Time) (script.Input, string) {
	if in.set {
		samples := map[string]script.Sample{}
		n, old := 0, 0
		for k, s := range in.samples {
			switch {
			case s.point.Tombstone%2 == 1:
				samples[k] = script.Sample{Time: s.point.Time, Deleted: true}
			case in.tooOld(s, now):
				old++
			default:
				samples[k] = script.Sample{Value: scriptValue(s.point), Time: s.point.Time}
				n++
			}
		}
		if n == 0 && old > 0 {
			return script.Input{}, fmt.Sprintf("is older than %v", in.maxAge)
		}
		if n == 0 {
			return script.Input{}, "has no value"
		}
		return script.Input{Value: script.NewSet(samples)}, ""
	}

	for _, s := range in.samples {
		if s.point.Tombstone%2 == 1 {
			break
		}
		if in.tooOld(s, now) {
			return script.Input{}, fmt.Sprintf("is older than %v", in.maxAge)
		}
		return script.Input{Value: scriptValue(s.point), Time: s.point.Time}, ""
	}
	return script.Input{}, "has no value"
}

// scriptValue returns the value of a point as a script gets it
func scriptValue(p data.Point) any {
	if p.Numeric() {
		return p.Val()
	}
	if t, err := p.ValueTime(); err == nil {
		return t
	}
	return p.Txt()
}

// functionMsg is a point received for an input, tagged with the start it
// belongs to so that one left over from an earlier configuration is dropped
type functionMsg struct {
	start  int
	input  int
	points data.Points
}

// FunctionClient runs the script of a function node
type FunctionClient struct {
	nc            *nats.Conn
	config        Function
	stop          chan struct{}
	newPoints     chan NewPoints
	newEdgePoints chan NewPoints
	source        chan functionMsg

	// points are the function's own, with its outputs and entered values
	points data.Points

	// prog is set while the function runs
	prog   *script.Program
	inputs []*functionInput
	subs   []*nats.Subscription
	starts int
	// sent holds the points at the nodes that outputs are sent to, by
	// output and key
	sent map[string]map[string]data.Point
	// isSet remembers which outputs were last assigned a set
	isSet map[string]bool

	// dirty is set when there is a reason to run
	dirty bool
	// trigger is the time of the newest input that arrived since the last
	// run, zero when something else causes the next one
	trigger time.Time
	// attempt is when the script last ran, and last when it last succeeded,
	// zero if inputs were missing since
	attempt, last time.Time
	nextPeriod    time.Time
	nextExpiry    time.Time
	timer         *time.Timer
}

// NewFunctionClient is the constructor for function clients
func NewFunctionClient(nc *nats.Conn, config Function) Client {
	return &FunctionClient{
		nc:            nc,
		config:        config,
		stop:          make(chan struct{}),
		newPoints:     make(chan NewPoints),
		newEdgePoints: make(chan NewPoints),
		source:        make(chan functionMsg),
	}
}

// Run the main logic for this client and blocks until stopped
func (c *FunctionClient) Run() error {
	c.timer = time.NewTimer(time.Hour)
	c.timer.Stop()
	defer c.timer.Stop()

	settled := time.NewTimer(time.Hour)
	settled.Stop()
	defer settled.Stop()
	pending, edited := false, false
	// not restarted while pending, so steady changes cannot put it off
	settle := func() {
		if !pending {
			pending = true
			settled.Reset(functionSettleDelay)
		}
	}

	// The tree decides whether the function may reach its nodes, and other
	// functions whether it is part of a loop, so look again when an edge is
	// added or deleted, or when a point that matters to loops changes. Edge
	// points reach the top as up.root.<node>.<parent>.<type>.<key>, and node
	// points as up.root.<node>.<type>.<key>.
	changed := make(chan struct{}, 1)
	subjects := []string{"up.root.*.*." + data.PointTypeTombstone + ".*"}
	for _, typ := range functionLoopTypes {
		subjects = append(subjects, "up.root.*."+typ+".*")
	}
	for _, s := range subjects {
		sub, err := c.nc.Subscribe(s, func(_ *nats.Msg) {
			select {
			case changed <- struct{}{}:
			default:
			}
		})
		if err != nil {
			return fmt.Errorf("function: error subscribing to changes: %w", err)
		}
		defer func() { _ = sub.Unsubscribe() }()
	}

	c.readOwn()
	c.start()
	defer c.halt()

	for {
		select {
		case <-c.stop:
			return nil

		case m := <-c.source:
			if m.start == c.starts {
				c.inputPoints(m.input, m.points)
				c.runIfDue()
			}

		case <-c.timer.C:
			c.runIfDue()

		case <-changed:
			settle()

		case <-settled.C:
			pending = false
			if edited {
				edited = false
				c.start()
			} else {
				c.recheck()
			}

		case pts := <-c.newPoints:
			if pts.ID != c.config.ID {
				break
			}
			if c.ownPoints(pts.Points) {
				edited = true
				settle()
			}
			c.runIfDue()

		case <-c.newEdgePoints:
		}
	}
}

// readOwn reads the function's points, for what its config cannot hold
func (c *FunctionClient) readOwn() {
	nodes, err := GetNodes(c.nc, "all", c.config.ID, "", false)
	if err != nil || len(nodes) == 0 {
		log.Printf("Function %v: error reading its points: %v", c.config.Description, err)
		return
	}
	c.mergeOwn(nodes[0].Points)
}

// setOwn keeps the newest point of each type and key, as the store does. The UI
// adds a deleted name again without counting up its tombstone, so Points.Add
// would leave it deleted.
func (c *FunctionClient) setOwn(p data.Point) {
	if p.Key == "" {
		p.Key = "0"
	}
	for i, cur := range c.points {
		if cur.Type == p.Type && cur.Key == p.Key {
			if !p.Time.Before(cur.Time) {
				c.points[i] = p
			}
			return
		}
	}
	c.points = append(c.points, p)
}

func (c *FunctionClient) mergeOwn(points data.Points) {
	for _, p := range points {
		c.setOwn(p)
	}
	f, err := decodeFunction(data.NodeEdge{ID: c.config.ID, Parent: c.config.Parent,
		Type: data.NodeTypeFunction, Points: c.points})
	if err != nil {
		log.Printf("Function %v: error in its points: %v", c.config.Description, err)
	}
	c.config = f
}

// ownPoints takes points that someone else wrote on the function, and reports
// whether they change its configuration. An output that was written, such as a
// total set back to 0, is what the next run reads.
func (c *FunctionClient) ownPoints(points data.Points) (edited bool) {
	for _, p := range points {
		switch {
		case p.Type == data.PointTypeError || p.Type == data.PointTypeDescription ||
			p.Type == data.PointTypeUnits:
		case p.Type == data.PointTypeInputValue && p.Tombstone%2 == 0 && c.prog != nil:
			if _, ok := c.config.InputValue[p.Key]; !ok {
				edited = true
				break
			}
			c.dirty = true
			if p.Time.After(c.trigger) {
				c.trigger = p.Time
			}
		case functionConfigTypes[p.Type]:
			edited = true
		}
	}
	c.mergeOwn(points)
	return edited
}

// check returns why the function may not run with its current configuration,
// or the script when it may
func (c *FunctionClient) check() (*script.Program, error) {
	prog, err := c.config.validate()
	if err != nil {
		return nil, err
	}

	// Every node comes from a point and the client has full access. Without
	// a check on the inputs, a function could show its user a node that user
	// cannot reach.
	for _, n := range sortedKeys(c.config.InputNode) {
		err := checkScope(c.nc, c.config.ID, c.config.Parent, mapText(c.config.InputNode, n, ""))
		if err != nil {
			return nil, fmt.Errorf("input %v refused: %w", n, err)
		}
	}
	for _, n := range sortedKeys(c.config.OutputNode) {
		if node := c.config.sendsTo(n); node != "" {
			if err := checkWriteTarget(c.nc, c.config.ID, c.config.Parent, node); err != nil {
				return nil, fmt.Errorf("output %v refused: %w", n, err)
			}
		}
	}

	return prog, c.checkLoop()
}

// recheck stops a function whose nodes have moved out of reach or that has
// become part of a loop, and starts one that may run again
func (c *FunctionClient) recheck() {
	if c.config.Disabled {
		return
	}
	_, err := c.check()
	switch {
	case err != nil:
		c.halt()
		c.setError(err.Error())
	case c.prog == nil:
		c.start()
	}
}

// halt stops running the script. Points already on their way are dropped by
// their start number.
func (c *FunctionClient) halt() {
	for _, s := range c.subs {
		if err := s.Unsubscribe(); err != nil {
			log.Println("Function: error unsubscribing:", err)
		}
	}
	c.starts++
	c.subs, c.inputs, c.prog = nil, nil, nil
	c.dirty = false
	c.timer.Stop()
}

// start begins running with the current configuration, replacing whatever was
// running before
func (c *FunctionClient) start() {
	c.halt()

	if c.config.Disabled {
		c.setError("")
		return
	}

	prog, err := c.check()
	if err == nil {
		err = c.listen()
	}
	if err == nil {
		err = c.readNodes()
	}
	if err != nil {
		c.halt()
		c.setError(err.Error())
		return
	}

	c.prog = prog
	c.isSet = map[string]bool{}
	c.dirty = true
	c.trigger, c.attempt, c.last = time.Time{}, time.Time{}, time.Time{}
	c.nextPeriod, c.nextExpiry = time.Time{}, time.Time{}
	if p := c.period(); p > 0 {
		c.nextPeriod = time.Now().Add(p)
	}
	c.runIfDue()
}

func (c *FunctionClient) period() time.Duration {
	return pointDuration(c.config.Period, time.Second, 0, functionMinInterval)
}

// listen subscribes to the points of the inputs, on the subject the store
// publishes accepted points of a node on. NATS does the filtering, so a
// function costs nothing for the points it does not use.
func (c *FunctionClient) listen() error {
	start := c.starts
	for i, n := range sortedKeys(c.config.InputNode) {
		node, key := mapText(c.config.InputNode, n, ""), mapText(c.config.InputKey, n, "0")
		c.inputs = append(c.inputs, &functionInput{
			name:     n,
			set:      key == data.PointValueAllKeys,
			optional: c.config.InputOptional[n],
			maxAge:   pointDuration(c.config.InputMaxAge[n], time.Second, 0, time.Second),
			samples:  map[string]functionSample{},
		})

		subject := fmt.Sprintf("up.%v.%v.%v.%v", node, node,
			mapText(c.config.InputType, n, data.PointTypeValue), key)
		sub, err := c.nc.Subscribe(subject, func(msg *nats.Msg) {
			points, err := data.DecodePoints(msg.Data)
			if err != nil {
				log.Println("Function: error decoding points:", err)
				return
			}
			select {
			case c.source <- functionMsg{start, i, points}:
			case <-c.stop:
			}
		})
		if err != nil {
			return fmt.Errorf("error subscribing to input %v: %w", n, err)
		}
		c.subs = append(c.subs, sub)
	}
	return nil
}

// readNodes reads the current values of the inputs and of the points that
// outputs are sent to. It runs after listen, so no value falls between the
// two.
func (c *FunctionClient) readNodes() error {
	nodes := map[string]data.Points{}
	read := func(id string) (data.Points, error) {
		if pts, ok := nodes[id]; ok {
			return pts, nil
		}
		n, err := GetNodes(c.nc, "all", id, "", false)
		if err != nil {
			return nil, fmt.Errorf("error reading node %v: %w", id, err)
		}
		if len(n) > 0 {
			nodes[id] = n[0].Points
		}
		return nodes[id], nil
	}

	for _, in := range c.inputs {
		pts, err := read(mapText(c.config.InputNode, in.name, ""))
		if err != nil {
			return err
		}
		typ, key := mapText(c.config.InputType, in.name, data.PointTypeValue), mapText(c.config.InputKey, in.name, "0")
		for _, p := range pts {
			if p.Type == typ && (in.set || p.Key == key) {
				in.samples[p.Key] = functionSample{p, p.Time}
			}
		}
	}

	c.sent = map[string]map[string]data.Point{}
	for _, n := range sortedKeys(c.config.OutputNode) {
		c.sent[n] = map[string]data.Point{}
		node := c.config.sendsTo(n)
		if node == "" {
			continue
		}
		pts, err := read(node)
		if err != nil {
			return err
		}
		typ := mapText(c.config.OutputType, n, data.PointTypeValue)
		for _, p := range pts {
			if p.Type == typ {
				c.sent[n][p.Key] = p
			}
		}
	}
	return nil
}

// inputPoints takes points that arrived for an input
func (c *FunctionClient) inputPoints(input int, points data.Points) {
	in := c.inputs[input]
	for _, p := range points {
		if p.Key == "" {
			p.Key = "0"
		}
		// a value read at the start can also arrive here
		if old, ok := in.samples[p.Key]; ok && !p.Time.After(old.point.Time) {
			continue
		}
		in.samples[p.Key] = functionSample{p, time.Now()}
		c.dirty = true
		if p.Time.After(c.trigger) {
			c.trigger = p.Time
		}
	}
}

// runIfDue runs the script if there is a reason to and the shortest interval
// has passed, and sets the timer for the next thing to do
func (c *FunctionClient) runIfDue() {
	if c.prog == nil {
		return
	}

	now := time.Now()
	if !c.nextPeriod.IsZero() && !now.Before(c.nextPeriod) {
		c.dirty = true
		c.nextPeriod = now.Add(c.period())
	}
	if !c.nextExpiry.IsZero() && !now.Before(c.nextExpiry) {
		c.dirty = true
	}

	due := c.attempt.Add(pointDuration(c.config.MinInterval, time.Second, functionMinInterval, functionMinInterval))
	if c.dirty && !now.Before(due) {
		c.dirty = false
		c.attempt = now
		if err := c.run(now); err != nil {
			c.last = time.Time{}
			c.setError(err.Error())
		} else {
			c.last = now
			c.setError("")
		}
		c.trigger = time.Time{}
		due = now.Add(functionMinInterval)
	}

	// the next input to become too old
	c.nextExpiry = time.Time{}
	for _, in := range c.inputs {
		for _, s := range in.samples {
			if in.maxAge == 0 || s.point.Tombstone%2 == 1 || in.tooOld(s, now) {
				continue
			}
			if e := s.seen.Add(in.maxAge); c.nextExpiry.IsZero() || e.Before(c.nextExpiry) {
				c.nextExpiry = e
			}
		}
	}

	next := c.nextExpiry
	if !c.nextPeriod.IsZero() && (next.IsZero() || c.nextPeriod.Before(next)) {
		next = c.nextPeriod
	}
	if c.dirty && (next.IsZero() || due.Before(next)) {
		next = due
	}
	c.timer.Stop()
	if !next.IsZero() {
		c.timer.Reset(time.Until(next))
	}
}

// run runs the script and sends what it set
func (c *FunctionClient) run(now time.Time) error {
	r := script.Run{
		Now:     now,
		Inputs:  map[string]script.Input{},
		Outputs: map[string]any{},
		Print:   func(s string) { log.Printf("Function %v: %v", c.config.Description, s) },
	}
	if !c.last.IsZero() {
		r.Dt = now.Sub(c.last).Seconds()
	}

	for _, in := range c.inputs {
		v, problem := in.value(now)
		if problem != "" && !in.optional {
			return fmt.Errorf("input %v %v", in.name, problem)
		}
		r.Inputs[in.name] = v
	}
	for n := range c.config.InputValue {
		if p, ok := c.points.Find(data.PointTypeInputValue, n); ok {
			r.Inputs[n] = script.Input{Value: scriptValue(p), Time: p.Time}
		}
	}
	for n := range c.config.OutputNode {
		r.Outputs[n] = c.output(n)
	}
	state := map[string]data.Point{}
	r.State = map[string]any{}
	for _, p := range c.points {
		if p.Type == data.PointTypeFunctionState {
			state[p.Key] = p
			if p.Tombstone%2 == 0 {
				r.State[p.Key] = scriptValue(p)
			}
		}
	}

	res, err := c.prog.Run(r)
	if err != nil {
		return err
	}

	// all are checked before any is sent, so a run succeeds or fails as a
	// whole
	names := sortedKeys(res)
	for _, n := range names {
		if err := c.checkResult(n, res[n]); err != nil {
			return fmt.Errorf("output %v: %w", n, err)
		}
	}
	for _, n := range names {
		if err := c.sendOutput(n, res[n], now); err != nil {
			return fmt.Errorf("error sending output %v: %w", n, err)
		}
	}

	// what the script's functions remember is stored on every change, so a
	// restart continues from where the last run was
	samples := map[string]script.Sample{}
	for k, v := range r.State {
		samples[k] = script.Sample{Value: v}
	}
	pts := c.changedOutput(data.PointTypeFunctionState, samples, state, false, now)
	if len(pts) > 0 {
		if err := SendNodePoints(c.nc, c.config.ID, pts, false); err != nil {
			return fmt.Errorf("error storing what the script remembers: %w", err)
		}
		for _, p := range pts {
			c.setOwn(p)
		}
	}
	return nil
}

// output returns the current value of an output, which is what the function
// has stored for it, or its initial value
func (c *FunctionClient) output(n string) any {
	samples := map[string]script.Sample{}
	for _, p := range c.points {
		if p.Type == n && p.Tombstone%2 == 0 {
			samples[p.Key] = script.Sample{Value: scriptValue(p), Time: p.Time}
		}
	}

	p, ok := c.points.Find(n, "")
	ok = ok && p.Tombstone%2 == 0
	if !ok && len(samples) == 0 {
		p, ok = c.points.Find(data.PointTypeOutputInitial, n)
		ok = ok && p.Tombstone%2 == 0
	}

	switch {
	case len(samples) > 1 || len(samples) == 1 && (!ok || c.isSet[n]):
		return script.NewSet(samples)
	case ok:
		return scriptValue(p)
	}
	return nil
}

func (c *FunctionClient) checkResult(n string, v any) error {
	s, ok := v.(*script.Set)
	if !ok {
		return nil
	}
	if mapText(c.config.OutputKey, n, "") != "" && c.config.sendsTo(n) != "" {
		return errors.New("a key cannot be set for an output with several keys")
	}
	if len(s.Samples()) > functionMaxKeys {
		return fmt.Errorf("there are more than %v keys", functionMaxKeys)
	}
	for k := range s.Samples() {
		if err := data.CheckSubjectToken("key", k); err != nil {
			return err
		}
	}
	return nil
}

// sendOutput writes a result to the function, and to the node it is sent to
func (c *FunctionClient) sendOutput(n string, v any, now time.Time) error {
	set, isSet := v.(*script.Set)
	c.isSet[n] = isSet

	samples := map[string]script.Sample{"0": {Value: v}}
	if isSet {
		samples = set.Samples()
	}

	own := map[string]data.Point{}
	for _, p := range c.points {
		if p.Type == n {
			own[p.Key] = p
		}
	}
	repeat := c.config.OutputRepeat[n]
	pts := c.changedOutput(n, samples, own, repeat, now)
	if err := c.send(c.config.ID, n, pts); err != nil {
		return err
	}
	for _, p := range pts {
		c.setOwn(p)
	}

	node := c.config.sendsTo(n)
	if node == "" {
		return nil
	}
	if key := mapText(c.config.OutputKey, n, ""); key != "" {
		samples = map[string]script.Sample{key: samples["0"]}
	}
	pts = c.changedOutput(mapText(c.config.OutputType, n, data.PointTypeValue), samples, c.sent[n], repeat, now)
	if err := c.send(node, n, pts); err != nil {
		return err
	}
	for _, p := range pts {
		c.sent[n][p.Key] = p
	}
	return nil
}

// changedOutput returns the points to write for the samples of an output, given
// those that are there already
func (c *FunctionClient) changedOutput(typ string, samples map[string]script.Sample,
	current map[string]data.Point, repeat bool, now time.Time) (ret data.Points) {

	for _, k := range sortedKeys(samples) {
		s := samples[k]
		cur, exists := current[k]
		deleted := cur.Tombstone%2 == 1

		p := data.Point{Type: typ, Key: k, Origin: c.config.ID, Tombstone: cur.Tombstone}
		switch v := s.Value.(type) {
		case float64:
			p.PutFloat(v)
		case string:
			p.PutString(v)
		case time.Time:
			p.PutTime(v)
		}

		switch {
		case s.Deleted:
			if !exists || deleted {
				continue
			}
			p.DataType, p.Data = cur.DataType, cur.Data
			p.Tombstone++
			p.Time = s.Time
			if !p.Time.After(cur.Time) {
				continue
			}
			ret = append(ret, p)
			continue
		case !s.Time.IsZero():
			// a copy keeps its time, and is written once
			if exists && !s.Time.After(cur.Time) {
				continue
			}
			p.Time = s.Time
		default:
			if exists && !deleted && !repeat && data.SameValue(cur, p) {
				continue
			}
			p.Time = c.trigger
			if p.Time.IsZero() || !p.Time.After(cur.Time) {
				p.Time = now
			}
			if !p.Time.After(cur.Time) {
				p.Time = cur.Time.Add(time.Microsecond)
			}
		}
		if deleted {
			p.Tombstone++
		}
		ret = append(ret, p)
	}
	return ret
}

// send writes the points of an output to a node. They are samples, so a policy
// there may limit what is stored, unless the output is a setting.
func (c *FunctionClient) send(node, output string, points data.Points) error {
	if len(points) == 0 {
		return nil
	}
	if c.config.OutputSetting[output] {
		return SendNodePoints(c.nc, node, points, false)
	}
	return SendNodePointsPolicy(c.nc, node, data.PointValueRecordSample, points, false)
}

// setError writes the node's error point when it changes
func (c *FunctionClient) setError(errS string) {
	if c.config.Error == errS {
		return
	}
	if errS != "" {
		log.Printf("Function %v: %v", c.config.Description, errS)
	}

	p := data.NewPointString(data.PointTypeError, "0", errS)
	p.Time = time.Now()
	p.Origin = c.config.ID
	if err := SendNodePoint(c.nc, c.config.ID, p, false); err != nil {
		log.Println("Function: error sending error point:", err)
		return
	}
	c.setOwn(p)
	c.config.Error = errS
}

// Stop sends a signal to the Run function to exit
func (c *FunctionClient) Stop(_ error) {
	close(c.stop)
}

// Points is called by the Manager when new points for this
// node are received.
func (c *FunctionClient) Points(nodeID string, points []data.Point) {
	c.newPoints <- NewPoints{nodeID, "", points}
}

// EdgePoints is called by the Manager when new edge points for this
// node are received.
func (c *FunctionClient) EdgePoints(nodeID, parentID string, points []data.Point) {
	c.newEdgePoints <- NewPoints{nodeID, parentID, points}
}
