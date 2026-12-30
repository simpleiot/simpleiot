package client

import (
	"errors"
	"fmt"
	"log"
	"reflect"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
)

// pointAckTimeout is how long a write waits for the store to confirm a point.
// The store answers in milliseconds once it is running, but it can take
// seconds while it recovers streams at start-up or works through a backlog,
// and a write that is only slow should not be reported as a failure. A store
// that is not there at all still fails immediately, because NATS reports that
// no one is listening. This matches the timeout node requests use.
const pointAckTimeout = 20 * time.Second

// SendNodePoint sends a node point using the nats protocol
func SendNodePoint(nc *nats.Conn, nodeID string, point data.Point, ack bool) error {
	points := data.Points{point}
	return SendNodePoints(nc, nodeID, points, ack)
}

// SendEdgePoint sends a edge point using the nats protocol
func SendEdgePoint(nc *nats.Conn, nodeID, parentID string, point data.Point, ack bool) error {
	points := data.Points{point}
	return SendEdgePoints(nc, nodeID, parentID, points, ack)
}

// SendNodePoints sends node points using the nats protocol.
func SendNodePoints(nc *nats.Conn, nodeID string, points data.Points, ack bool) error {
	return SendPoints(nc, SubjectNodePoints(nodeID), points, ack)
}

// SendEdgePoints sends edge points using the nats protocol.
// Edge points are sent as a batch (single message) because the store requires
// atomicity — new edges need nodeType and tombstone in the same message.
func SendEdgePoints(nc *nats.Conn, nodeID, parentID string, points data.Points, ack bool) error {
	if parentID == "" {
		parentID = "none"
	}
	return SendPointsBatch(nc, SubjectEdgePoints(nodeID, parentID), points, ack)
}

// SendPoints sends points to specified base subject. Each point is sent as a
// separate NATS message with type/key appended to the subject:
// <baseSubject>.<type>.<key>
func SendPoints(nc *nats.Conn, baseSubject string, points data.Points, ack bool) error {
	return sendPoints(nc, baseSubject, points, ack, nil)
}

// SendSamples sends points a client publishes about its own node, or a child
// node it runs, and marks them as samples so a recording policy can limit how
// many are stored. config is the client's struct for the node. A type that is
// a field tagged record:"config" there is sent as a setting, which is always
// stored; every other type is a sample, whether or not the struct has it. Tag
// the settings the client itself writes, such as a reset it clears.
func SendSamples(nc *nats.Conn, nodeID string, config any, points data.Points, ack bool) error {
	settings := recordConfigTypes(config)
	return sendPoints(nc, SubjectNodePoints(nodeID), points, ack, func(p data.Point) string {
		if settings[p.Type] {
			return ""
		}
		return data.PointValueRecordSample
	})
}

// SendNodePointsPolicy sends node points that all carry one value of
// RecordPolicyHeader. A client uses it when it decides for itself which
// points are stored.
func SendNodePointsPolicy(nc *nats.Conn, nodeID, policy string, points data.Points, ack bool) error {
	return sendPoints(nc, SubjectNodePoints(nodeID), points, ack,
		func(data.Point) string { return policy })
}

// samplePolicy marks every point as a sample
func samplePolicy(data.Point) string { return data.PointValueRecordSample }

// recordConfigCache keeps the result of recordConfigTypes by struct type
var recordConfigCache sync.Map

// recordConfigTypes returns the point types a client's struct tags as
// configuration
func recordConfigTypes(config any) map[string]bool {
	t := reflect.TypeOf(config)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	if c, ok := recordConfigCache.Load(t); ok {
		return c.(map[string]bool)
	}

	ret := map[string]bool{}
	for i := range t.NumField() {
		f := t.Field(i)
		if typ := f.Tag.Get("point"); typ != "" && f.Tag.Get("record") == "config" {
			ret[typ] = true
		}
	}
	recordConfigCache.Store(t, ret)
	return ret
}

// sendPoints sends points as SendPoints does. policy, when set, returns the
// RecordPolicyHeader for a point, "" for none.
func sendPoints(nc *nats.Conn, baseSubject string, points data.Points, ack bool,
	policy func(data.Point) string) error {

	for _, p := range points {
		if p.Time.IsZero() {
			p.Time = time.Now()
		}

		typ := p.Type
		if typ == "" {
			typ = "_"
		}
		key := p.Key
		if key == "" {
			key = "0"
		}
		subject := baseSubject + "." + typ + "." + key
		pts := data.Points{p}
		d := pts.Encode()
		if err := data.CheckMessageSize(len(d)); err != nil {
			return fmt.Errorf("point %v.%v: %w", typ, key, err)
		}

		m := &nats.Msg{Subject: subject, Data: d}
		if policy != nil {
			if v := policy(p); v != "" {
				m.Header = nats.Header{RecordPolicyHeader: []string{v}}
			}
		}

		if ack {
			msg, err := nc.RequestMsg(m, pointAckTimeout)
			if err != nil {
				return err
			}
			if len(msg.Data) > 0 {
				return errors.New(string(msg.Data))
			}
		} else {
			if err := nc.PublishMsg(m); err != nil {
				return err
			}
		}
	}

	return nil
}

// SendPointsBatch sends all points in a single NATS message. Used for edge
// points where atomicity is required (e.g., nodeType + tombstone must arrive together).
func SendPointsBatch(nc *nats.Conn, subject string, points data.Points, ack bool) error {
	for i := range points {
		if points[i].Time.IsZero() {
			points[i].Time = time.Now()
		}
	}
	d := points.Encode()
	if err := data.CheckMessageSize(len(d)); err != nil {
		return err
	}

	if ack {
		msg, err := nc.Request(subject, d, pointAckTimeout)
		if err != nil {
			return err
		}
		if len(msg.Data) > 0 {
			return errors.New(string(msg.Data))
		}
	} else {
		if err := nc.Publish(subject, d); err != nil {
			return err
		}
	}

	return nil
}

// SubscribePoints subscripts to point updates for a node and executes a callback
// when new points arrive. stop() can be called to clean up the subscription
func SubscribePoints(nc *nats.Conn, id string, callback func(points []data.Point)) (stop func(), err error) {
	// Subscribe to p.<id>.> to match p.<id>.<type>.<key>
	psub, err := nc.Subscribe(SubjectNodePoints(id)+".>", func(msg *nats.Msg) {
		points, err := data.DecodePoints(msg.Data)
		if err != nil {
			log.Println("Error decoding points:", err)
			return
		}

		callback(points)
	})

	return func() {
		err := psub.Unsubscribe()
		if err != nil {
			log.Println("Unsubscribe points error:", err)
		}
	}, err
}

// SubscribeEdgePoints subscripts to edge point updates for a node and executes a callback
// when new points arrive. stop() can be called to clean up the subscription
func SubscribeEdgePoints(nc *nats.Conn, id, parent string, callback func(points []data.Point)) (stop func(), err error) {
	psub, err := nc.Subscribe(SubjectEdgePoints(id, parent), func(msg *nats.Msg) {
		points, err := data.DecodePoints(msg.Data)
		if err != nil {
			log.Println("Error decoding points:", err)
			return
		}

		callback(points)
	})

	return func() {
		err := psub.Unsubscribe()
		if err != nil {
			log.Println("Unsubscribe points error:", err)
		}
	}, err
}

// NewPoints is used to pass new points through channels in client drivers
type NewPoints struct {
	ID     string
	Parent string
	Points data.Points
}

func (np NewPoints) String() string {
	ret := fmt.Sprintf("New Points: ID:%v", np.ID)
	if np.Parent != "" {
		ret += fmt.Sprintf("  Parent:%v", np.Parent)
	}
	ret += "\n"
	ret += np.Points.String()
	return ret
}
