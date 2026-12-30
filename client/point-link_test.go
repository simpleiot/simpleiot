package client_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/server"
)

// linkRig records every point written to a node by a point link
type linkRig struct {
	t    *testing.T
	nc   *nats.Conn
	root data.NodeEdge
}

func newLinkRig(t *testing.T) *linkRig {
	t.Helper()
	nc, root, stop := scopeTestServer(t)
	t.Cleanup(stop)
	return &linkRig{t, nc, root}
}

func (r *linkRig) variable(id, parent string) {
	r.t.Helper()
	sendScopeNode(r.t, r.nc, client.Variable{ID: id, Parent: parent, Description: id})
}

// watch collects the points of a node that a link wrote, leaving out those
// any other writer sent
func (r *linkRig) watch(id, origin string) chan data.Point {
	r.t.Helper()
	ch := make(chan data.Point, 100)
	sub, err := r.nc.Subscribe("up."+id+"."+id+".*.*", func(msg *nats.Msg) {
		pts, err := data.DecodePoints(msg.Data)
		if err != nil {
			return
		}
		for _, p := range pts {
			if p.Origin == origin {
				ch <- p
			}
		}
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = sub.Unsubscribe() })
	return ch
}

func (r *linkRig) send(id, typ, key string, v float64) data.Point {
	r.t.Helper()
	p := data.NewPointFloat(typ, key, v)
	p.Time = time.Now()
	p.Origin = "test"
	if err := client.SendNodePoint(r.nc, id, p, true); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func (r *linkRig) expect(ch chan data.Point, typ, key string, v float64) data.Point {
	r.t.Helper()
	select {
	case p := <-ch:
		if p.Type != typ || p.Key != key || p.Val() != v {
			r.t.Fatalf("expected %v.%v = %v, got %v", typ, key, v, p)
		}
		return p
	case <-time.After(3 * time.Second):
		r.t.Fatalf("timeout waiting for %v.%v = %v", typ, key, v)
	}
	return data.Point{}
}

func (r *linkRig) expectNone(ch chan data.Point) {
	r.t.Helper()
	select {
	case p := <-ch:
		r.t.Fatalf("unexpected copy: %v", p)
	case <-time.After(300 * time.Millisecond):
	}
}

func (r *linkRig) linkError(id string) string {
	r.t.Helper()
	nodes, err := client.GetNodes(r.nc, "all", id, "", false)
	if err != nil || len(nodes) == 0 {
		r.t.Fatalf("error reading link: %v", err)
	}
	s, _ := nodes[0].Points.Text(data.PointTypeError, "")
	return s
}

// waitError waits for the link's error to contain want, or to be empty when
// want is
func (r *linkRig) waitError(id, want string) {
	r.t.Helper()
	got := ""
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		got = r.linkError(id)
		if (want == "" && got == "") || (want != "" && strings.Contains(got, want)) {
			return
		}
	}
	r.t.Fatalf("link error: got %q, want %q", got, want)
}

// waitCopying waits until the link copies a point sent to its source
func (r *linkRig) waitCopying(ch chan data.Point, id, typ, key string) {
	r.t.Helper()
	for start := time.Now(); time.Since(start) < 5*time.Second; {
		r.send(id, typ, key, -1)
		select {
		case <-ch:
			// let any copy still on its way arrive
			for {
				select {
				case <-ch:
				case <-time.After(200 * time.Millisecond):
					return
				}
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	r.t.Fatal("link did not start copying")
}

func TestPointLinkKeysAndRename(t *testing.T) {
	r := newLinkRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	r.variable("dst2", r.root.ID)

	copies := r.watch("dst", "link")
	renamed := r.watch("dst2", "link2")

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", PointKey: []string{"cpu", "gpu"},
		DestNodeID: "dst"})
	sendScopeNode(t, r.nc, client.PointLink{ID: "link2", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", PointKey: []string{"cpu"},
		DestNodeID: "dst2", DestPointType: "board", DestPointKey: "main"})

	r.waitCopying(copies, "src", "temp", "cpu")
	r.waitCopying(renamed, "src", "temp", "cpu")
	// both links copy the points that wait sent
	for _, ch := range []chan data.Point{copies, renamed} {
		for len(ch) > 0 {
			<-ch
		}
	}

	sent := r.send("src", "temp", "cpu", 40)
	got := r.expect(copies, "temp", "cpu", 40)
	if !got.Time.Equal(sent.Time) {
		t.Errorf("copy should keep its time: got %v, want %v", got.Time, sent.Time)
	}
	r.expect(renamed, "board", "main", 40)

	r.send("src", "temp", "gpu", 50)
	r.expect(copies, "temp", "gpu", 50)

	r.send("src", "temp", "soc", 60)
	r.send("src", "fan", "cpu", 70)
	r.expectNone(copies)
	r.expectNone(renamed)
}

func TestPointLinkAllKeysAndDisable(t *testing.T) {
	r := newLinkRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	copies := r.watch("dst", "link")

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", DestNodeID: "dst"})
	r.waitCopying(copies, "src", "temp", "cpu")

	r.send("src", "temp", "other", 5)
	r.expect(copies, "temp", "other", 5)

	r.send("link", data.PointTypeDisabled, "", 1)
	time.Sleep(200 * time.Millisecond)
	r.send("src", "temp", "other", 6)
	r.expectNone(copies)
}

func TestPointLinkOppositeDirections(t *testing.T) {
	r := newLinkRig(t)
	r.variable("a", r.root.ID)
	r.variable("b", r.root.ID)
	toB := r.watch("b", "linkAB")
	toA := r.watch("a", "linkBA")

	sendScopeNode(t, r.nc, client.PointLink{ID: "linkAB", Parent: r.root.ID,
		NodeID: "a", PointType: "temp", DestNodeID: "b", SendOnStart: true})
	sendScopeNode(t, r.nc, client.PointLink{ID: "linkBA", Parent: r.root.ID,
		NodeID: "b", PointType: "temp", DestNodeID: "a", SendOnStart: true})
	r.waitCopying(toB, "a", "temp", "0")
	r.waitCopying(toA, "b", "temp", "0")

	r.send("a", "temp", "0", 12)
	r.expect(toB, "temp", "0", 12)
	r.expectNone(toB)
	r.expectNone(toA)
}

func TestPointLinkSendOnStart(t *testing.T) {
	r := newLinkRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	r.variable("dst2", r.root.ID)
	cpu := r.send("src", "temp", "cpu", 40)
	r.send("src", "temp", "gpu", 50)

	off := r.watch("dst", "off")
	on := r.watch("dst2", "on")

	sendScopeNode(t, r.nc, client.PointLink{ID: "on", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", DestNodeID: "dst2", SendOnStart: true})
	sendScopeNode(t, r.nc, client.PointLink{ID: "off", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", DestNodeID: "dst"})

	got := map[string]data.Point{}
	for range 2 {
		select {
		case p := <-on:
			got[p.Key] = p
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for current values")
		}
	}
	if got["cpu"].Val() != 40 || got["gpu"].Val() != 50 {
		t.Fatalf("wrong values sent on start: %v", got)
	}
	if !got["cpu"].Time.Equal(cpu.Time) {
		t.Error("a value sent on start should keep its time")
	}
	r.expectNone(on)
	r.expectNone(off)

	r.waitCopying(off, "src", "temp", "cpu")
}

func TestPointLinkRefused(t *testing.T) {
	r := newLinkRig(t)
	for _, g := range []string{"g1", "g2"} {
		sendScopeNode(t, r.nc, client.Group{ID: g, Parent: r.root.ID, Description: g})
	}
	r.variable("inside", "g1")
	r.variable("outside", "g2")
	r.variable("dst", "g1")
	copies := r.watch("dst", "link")

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: "g1",
		NodeID: "outside", PointType: "temp", DestNodeID: "dst"})
	r.waitError("link", "source refused")
	r.send("outside", "temp", "0", 1)
	r.expectNone(copies)

	// moving the source within reach starts the link
	if err := client.MoveNode(r.nc, "outside", "g2", "g1", "test"); err != nil {
		t.Fatal(err)
	}
	r.waitError("link", "")
	r.waitCopying(copies, "outside", "temp", "0")

	// and moving it away again stops it
	if err := client.MoveNode(r.nc, "outside", "g1", "g2", "test"); err != nil {
		t.Fatal(err)
	}
	r.waitError("link", "source refused")
	r.send("outside", "temp", "0", 2)
	r.expectNone(copies)

	// a destination out of reach, and a credential, are refused
	sendScopeNode(t, r.nc, client.PointLink{ID: "link2", Parent: "g1",
		NodeID: "inside", PointType: "temp", DestNodeID: "outside"})
	r.waitError("link2", "destination refused")
	sendScopeNode(t, r.nc, client.PointLink{ID: "link3", Parent: "g1",
		NodeID: "inside", PointType: data.PointTypePass, DestNodeID: "dst"})
	r.waitError("link3", "credential")
	sendScopeNode(t, r.nc, client.PointLink{ID: "link4", Parent: "g1",
		NodeID: "inside", PointType: "temp", DestNodeID: "dst", DestPointKey: "x"})
	r.waitError("link4", "exactly one source key")
}

// A link's copy reaches the MCU once, and what the MCU echoes back is not
// published.
func TestPointLinkToMCU(t *testing.T) {
	rig, cleanup := setupShellRig(t, nil)
	defer cleanup()
	r := &linkRig{t: t, nc: rig.nc}
	r.root.ID = server.TestServerOptions.ID

	r.variable("src", r.root.ID)
	copies := r.watch(rig.nodeID, "link")
	fromMCU := r.watch(rig.nodeID, "")

	sendScopeNode(t, rig.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", DestNodeID: rig.nodeID})
	r.waitCopying(copies, "src", "temp", "cpu")

	// drain returns the temp lines that arrive, waiting up to first for one
	drain := func(first time.Duration) (lines []string) {
		wait := first
		for {
			select {
			case l := <-rig.lines:
				if strings.Contains(l, "temp") {
					lines = append(lines, l)
					wait = 300 * time.Millisecond
				}
			case <-time.After(wait):
				return lines
			}
		}
	}
	drain(time.Second)

	r.send("src", "temp", "cpu", 41.5)
	lines := drain(5 * time.Second)
	if len(lines) != 1 || !strings.Contains(lines[0], "41.5") {
		t.Fatalf("expected one temp line at the MCU, got %q", lines)
	}

	// the MCU echoes what it was sent, with the same time
	rig.send(strings.Replace(lines[0], "p ", "pt ", 1))
	for {
		select {
		case p := <-fromMCU:
			if p.Type == "temp" {
				t.Fatalf("echo was published: %v", p)
			}
			continue
		case <-time.After(500 * time.Millisecond):
		}
		break
	}
}

// Points of a node placed below a serial node neither configure the link nor
// reach the MCU.
func TestSerialChildNodePoints(t *testing.T) {
	rig, cleanup := setupShellRig(t, nil)
	defer cleanup()
	r := &linkRig{t: t, nc: rig.nc}

	r.variable("child", rig.nodeID)
	r.variable("mirrored", server.TestServerOptions.ID)
	err := client.MirrorNode(rig.nc, "mirrored", server.TestServerOptions.ID, rig.nodeID, "test")
	if err != nil {
		t.Fatal(err)
	}

	// adding a child restarts the client; wait for the link to settle
	rig.send("pt uptime 0 INT 1")
	time.Sleep(1500 * time.Millisecond)
	for len(rig.lines) > 0 {
		<-rig.lines
	}

	for _, id := range []string{"child", "mirrored"} {
		r.send(id, "pumpSetting", "", 3)
		r.send(id, data.PointTypeRxReset, "", 1)
		r.send(id, data.PointTypeDisabled, "", 1)
		r.send(id, data.PointTypeBaud, "", 1)
	}

	select {
	case l := <-rig.lines:
		t.Fatalf("a child's point caused %q to be sent to the MCU", l)
	case <-time.After(time.Second):
	}
	if n := rig.getNode(); n.Disabled || n.RxReset {
		t.Errorf("a child's points changed the serial node: %+v", n)
	}
}

func (r *linkRig) input(id, name, node, typ, key string, maxAge float64) {
	r.t.Helper()
	sendScopeNode(r.t, r.nc, client.PointLinkInput{ID: id, Parent: "link", Description: name,
		Name: name, NodeID: node, PointType: typ, PointKey: key, MaxAge: maxAge})
}

func (r *linkRig) set(id string, p data.Point) {
	r.t.Helper()
	p.Origin = "test"
	if err := client.SendNodePoint(r.nc, id, p, true); err != nil {
		r.t.Fatal(err)
	}
}

func TestPointLinkExpression(t *testing.T) {
	r := newLinkRig(t)
	r.variable("board", r.root.ID)
	r.variable("dst", r.root.ID)
	results := r.watch("dst", "link")

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		DestNodeID: "dst", DestPointType: "hot", Expression: "max(a, b) * 2"})
	r.waitError("link", "at least one input")
	r.input("in-a", "a", "board", "temp", "cpu", 0)
	r.input("in-b", "b", "board", "temp", "gpu", 1)

	// nothing is published while an input is missing
	r.waitError("link", "has no value")
	r.send("board", "temp", "cpu", 40)
	r.waitError("link", "input b has no value")
	r.expectNone(results)

	r.send("board", "temp", "gpu", 30)
	r.expect(results, "hot", "0", 80)
	r.waitError("link", "")
	if n := len(storedPoints(t, r.nc, r.root.ID, r.root.ID, "dst", "hot")); n != 1 {
		t.Errorf("stored %v results, want 1", n)
	}

	// an input that is too old stops the link, and says so by itself
	r.waitError("link", "input b is older than 1s")
	r.send("board", "temp", "cpu", 50)
	r.expectNone(results)
	r.send("board", "temp", "gpu", 60)
	r.expect(results, "hot", "0", 120)
	r.waitError("link", "")

	// from here on, no age limit. Each change restarts the link, so inputs
	// are sent until it shows that it took the change.
	r.set("in-b", data.NewPointFloat(data.PointTypeMaxAge, "", 0))
	sendUntil := func(done func() bool) {
		t.Helper()
		for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(50 * time.Millisecond) {
			if done() {
				return
			}
			r.send("board", "temp", "gpu", 10)
		}
		t.Fatalf("the link did not take the change; error: %q", r.linkError("link"))
	}
	drain := func() (last float64) {
		for {
			select {
			case p := <-results:
				last = p.Val()
			case <-time.After(300 * time.Millisecond):
				return last
			}
		}
	}

	// a result that is not a number is not published
	r.set("link", data.NewPointString(data.PointTypeExpression, "", "a/(b-b)"))
	sendUntil(func() bool { return strings.Contains(r.linkError("link"), "not a number") })
	drain()
	r.send("board", "temp", "gpu", 61)
	r.expectNone(results)
	r.set("link", data.NewPointString(data.PointTypeExpression, "", "a + c"))
	r.waitError("link", "no input named c")
	r.send("board", "temp", "gpu", 62)
	r.expectNone(results)

	// the result follows a policy on the destination
	setPolicy(t, r.nc, "dst", "hot", "none")
	stored := func() int {
		return len(storedPoints(t, r.nc, r.root.ID, r.root.ID, "dst", "hot"))
	}
	before := stored()
	r.set("link", data.NewPointString(data.PointTypeExpression, "", "a + b"))
	sendUntil(func() bool { return len(results) > 0 })
	if v := drain(); v != 60 {
		t.Errorf("result %v, want 60", v)
	}
	if n := stored(); n != before {
		t.Errorf("stored %v results with policy none", n-before)
	}
}

func TestPointLinkExpressionInterval(t *testing.T) {
	r := newLinkRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	results := r.watch("dst", "link")
	r.send("src", "temp", "", 1)

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		DestNodeID: "dst", DestPointType: "sum", Expression: "a + 1", MinInterval: 1, SendOnStart: true})
	r.input("in-a", "a", "src", "temp", "", 0)
	r.expect(results, "sum", "0", 2)

	// changes within the interval give one result, for the last of them
	for v := 2.0; v <= 5; v++ {
		r.send("src", "temp", "", v)
	}
	r.expectNone(results)
	r.expect(results, "sum", "0", 6)
	r.expectNone(results)
}

// The rules on what a link may read apply to each input
func TestPointLinkExpressionRefused(t *testing.T) {
	r := newLinkRig(t)
	sendScopeNode(t, r.nc, client.Group{ID: "g", Parent: r.root.ID, Description: "g"})
	r.variable("outside", r.root.ID)
	r.variable("in", "g")
	r.variable("dst", "g")
	results := r.watch("dst", "link")

	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: "g",
		DestNodeID: "dst", DestPointType: "out", Expression: "a"})
	r.input("in-a", "a", "outside", "temp", "", 0)
	r.waitError("link", "input a refused")
	r.send("outside", "temp", "", 1)
	r.expectNone(results)

	r.set("in-a", data.NewPointString(data.PointTypeNodeID, "", "in"))
	r.waitError("link", "has no value")
	r.set("in-a", data.NewPointString(data.PointTypePointType, "", data.PointTypePass))
	r.waitError("link", "credential")
	r.set("in-a", data.NewPointString(data.PointTypePointType, "", "temp"))
	r.waitError("link", "has no value")

	// what another link wrote is not an input
	p := data.NewPointFloat("temp", "", 5)
	p.Origin = "link"
	if err := client.SendNodePoint(r.nc, "in", p, true); err != nil {
		t.Fatal(err)
	}
	r.expectNone(results)
	r.send("in", "temp", "", 6)
	r.expect(results, "out", "0", 6)
}
