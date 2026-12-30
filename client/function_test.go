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

// fnRig records every point written to a node by a function
type fnRig struct {
	t    *testing.T
	nc   *nats.Conn
	root data.NodeEdge
}

func newFnRig(t *testing.T) *fnRig {
	t.Helper()
	nc, root, stop := scopeTestServer(t)
	t.Cleanup(stop)
	return &fnRig{t, nc, root}
}

func (r *fnRig) variable(id, parent string) {
	r.t.Helper()
	sendScopeNode(r.t, r.nc, client.Variable{ID: id, Parent: parent, Description: id})
}

// watch collects the points of a node that a function wrote, leaving out those
// any other writer sent
func (r *fnRig) watch(id, origin string) chan data.Point {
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

func (r *fnRig) send(id, typ, key string, v float64) data.Point {
	r.t.Helper()
	p := data.NewPointFloat(typ, key, v)
	p.Time = time.Now()
	p.Origin = "test"
	if err := client.SendNodePoint(r.nc, id, p, true); err != nil {
		r.t.Fatal(err)
	}
	return p
}

func (r *fnRig) expect(ch chan data.Point, typ, key string, v float64) data.Point {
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

func (r *fnRig) expectNone(ch chan data.Point) {
	r.t.Helper()
	select {
	case p := <-ch:
		r.t.Fatalf("unexpected copy: %v", p)
	case <-time.After(300 * time.Millisecond):
	}
}

func (r *fnRig) fnError(id string) string {
	r.t.Helper()
	nodes, err := client.GetNodes(r.nc, "all", id, "", false)
	if err != nil || len(nodes) == 0 {
		r.t.Fatalf("error reading function: %v", err)
	}
	s, _ := nodes[0].Points.Text(data.PointTypeError, "")
	return s
}

// waitError waits for the function's error to contain want, or to be empty when
// want is
func (r *fnRig) waitError(id, want string) {
	r.t.Helper()
	got := ""
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		got = r.fnError(id)
		if (want == "" && got == "") || (want != "" && strings.Contains(got, want)) {
			return
		}
	}
	r.t.Fatalf("function error: got %q, want %q", got, want)
}

// A copy reaches the MCU once, and what the MCU echoes back is not published.
func TestFunctionToMCU(t *testing.T) {
	rig, cleanup := setupShellRig(t, nil)
	defer cleanup()
	r := &fnRig{t: t, nc: rig.nc}
	r.root.ID = server.TestServerOptions.ID

	r.variable("src", r.root.ID)
	r.send("src", "temp", "cpu", 1)
	copies := r.watch(rig.nodeID, "fn")
	fromMCU := r.watch(rig.nodeID, "")

	r.function(client.Function{Script: "out.temps = temps",
		InputNode: m{"temps": "src"}, InputType: m{"temps": "temp"}, InputKey: m{"temps": "*"},
		OutputNode: m{"temps": rig.nodeID}, OutputType: m{"temps": "temp"}})
	r.expect(copies, "temp", "cpu", 1)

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

// Points of a node placed below a serial node neither configure it nor
// reach the MCU.
func TestSerialChildNodePoints(t *testing.T) {
	rig, cleanup := setupShellRig(t, nil)
	defer cleanup()
	r := &fnRig{t: t, nc: rig.nc}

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

// m is the settings of inputs or outputs, by name
type m = map[string]string

func (r *fnRig) function(f client.Function) {
	r.t.Helper()
	if f.ID == "" {
		f.ID = "fn"
	}
	if f.Parent == "" {
		f.Parent = r.root.ID
	}
	if f.Description == "" {
		f.Description = f.ID
	}
	sendScopeNode(r.t, r.nc, f)
}

func (r *fnRig) set(id string, p data.Point) {
	r.t.Helper()
	p.Origin = "test"
	if p.Time.IsZero() {
		p.Time = time.Now()
	}
	if err := client.SendNodePoint(r.nc, id, p, true); err != nil {
		r.t.Fatal(err)
	}
}

func (r *fnRig) point(id, typ, key string) data.Point {
	r.t.Helper()
	nodes, err := client.GetNodes(r.nc, "all", id, "", false)
	if err != nil || len(nodes) == 0 {
		r.t.Fatalf("error reading %v: %v", id, err)
	}
	p, _ := nodes[0].Points.Find(typ, key)
	return p
}

// waitValue waits until a point has a value
func (r *fnRig) waitValue(id, typ, key string, want float64) data.Point {
	r.t.Helper()
	var p data.Point
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(20 * time.Millisecond) {
		p = r.point(id, typ, key)
		if p.DataType != data.PointDataTypeUnknown && p.Tombstone%2 == 0 && p.Val() == want {
			return p
		}
	}
	r.t.Fatalf("%v %v.%v: got %v, want %v; error %q", id, typ, key, p, want, r.fnError("fn"))
	return p
}

// Each output is a point on the function, and one with a node goes there too
func TestFunctionOutputs(t *testing.T) {
	r := newFnRig(t)
	r.variable("board", r.root.ID)
	r.variable("dst", r.root.ID)
	r.send("board", "temp", "cpu", 40)
	r.send("board", "temp", "gpu", 30)
	onDst := r.watch("dst", "fn")

	r.function(client.Function{
		Script: `
out.hot = max(cpu, gpu)
out.fan = clamp((out.hot - target) * 2, 0, 100)
out.name = "hot" if out.hot > 60 else "ok"
`,
		InputNode:  m{"cpu": "board", "gpu": "board"},
		InputType:  m{"cpu": "temp", "gpu": "temp"},
		InputKey:   m{"cpu": "cpu", "gpu": "gpu"},
		InputValue: map[string]float64{"target": 30},
		OutputNode: m{"hot": "self", "fan": "dst", "name": "self"},
		OutputType: m{"fan": "fanSpeed"},
		OutputKey:  m{"fan": "main"},
	})

	// it runs at the start
	r.expect(onDst, "fanSpeed", "main", 20)
	r.waitValue("fn", "hot", "0", 40)
	r.waitValue("fn", "fan", "0", 20)
	if p := r.point("fn", "name", "0"); p.Txt() != "ok" {
		t.Errorf("name: got %v", p)
	}

	// an output that does not change is not sent, and one that does has the
	// time of the input
	r.send("board", "temp", "gpu", 35)
	r.expectNone(onDst)
	sent := r.send("board", "temp", "gpu", 70)
	if p := r.expect(onDst, "fanSpeed", "main", 80); !p.Time.Equal(sent.Time) {
		t.Errorf("time: got %v, want %v", p.Time, sent.Time)
	}

	// an input that is removed, and then added again as the UI does
	del := data.Point{Type: data.PointTypeInputValue, Key: "target", Tombstone: 1}
	r.set("fn", del)
	r.waitError("fn", "target")
	r.send("fn", data.PointTypeInputValue, "target", 30)
	r.waitError("fn", "")

	// an entered value can change at any time
	r.send("fn", data.PointTypeInputValue, "target", 60)
	r.expect(onDst, "fanSpeed", "main", 20)
	r.waitError("fn", "")
}

// A copy of a set keeps the time of each key, follows keys that appear, and
// deletes a key that is deleted at its source
func TestFunctionCopySet(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	r.variable("picked", r.root.ID)
	cpu := r.send("src", "temp", "cpu", 40)
	all := r.watch("dst", "fn")
	picked := r.watch("picked", "fn2")

	set := client.Function{Script: "out.temps = temps",
		InputNode: m{"temps": "src"}, InputType: m{"temps": "temp"}, InputKey: m{"temps": "*"},
		OutputNode: m{"temps": "dst"}, OutputType: m{"temps": "board"}}
	r.function(set)
	set.ID, set.Script = "fn2", `out.temps = pick(temps, "gpu")`
	set.OutputNode = m{"temps": "picked"}
	r.function(set)

	if p := r.expect(all, "board", "cpu", 40); !p.Time.Equal(cpu.Time) {
		t.Errorf("time: got %v, want %v", p.Time, cpu.Time)
	}
	gpu := r.send("src", "temp", "gpu", 50)
	for _, ch := range []chan data.Point{all, picked} {
		if p := r.expect(ch, "board", "gpu", 50); !p.Time.Equal(gpu.Time) {
			t.Errorf("time: got %v, want %v", p.Time, gpu.Time)
		}
	}
	r.expectNone(picked)

	// a key is sent again when it is measured again, even with the same value
	r.send("src", "temp", "gpu", 50)
	r.expect(all, "board", "gpu", 50)
	r.expect(picked, "board", "gpu", 50)

	r.set("src", data.Point{Type: "temp", Key: "gpu", Tombstone: 1})
	for _, ch := range []chan data.Point{all, picked} {
		if p := r.expect(ch, "board", "gpu", 50); p.Tombstone%2 != 1 {
			t.Errorf("the copy of a deleted key was not deleted: %v", p)
		}
	}
	p := data.NewPointFloat("temp", "gpu", 51)
	p.Tombstone = 2
	r.set("src", p)
	r.waitValue("dst", "board", "gpu", 51)

}

func TestFunctionRepeat(t *testing.T) {
	r := newFnRig(t)
	r.variable("dst", r.root.ID)
	sent := r.watch("dst", "fn")
	r.function(client.Function{Script: "out.once = 1\nout.again = 2", Period: 0.2,
		OutputNode: m{"once": "dst", "again": "dst"},
		OutputType: m{"once": "once", "again": "again"}, OutputRepeat: map[string]bool{"again": true}})
	count := map[string]int{}
	for end := time.After(1200 * time.Millisecond); ; {
		select {
		case p := <-sent:
			count[p.Type]++
			continue
		case <-end:
		}
		break
	}
	if count["once"] != 1 || count["again"] < 3 {
		t.Errorf("sent %v, want once 1 time and again on each run", count)
	}
}

// A missing or old input stops the function, which says so without a period
func TestFunctionOldInput(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.function(client.Function{Script: "out.r = a + 1",
		InputNode: m{"a": "src"}, InputType: m{"a": "temp"}, InputMaxAge: map[string]float64{"a": 1},
		OutputNode: m{"r": "self"}})
	r.waitError("fn", "input a has no value")
	r.send("src", "temp", "", 1)
	r.waitValue("fn", "r", "0", 2)
	r.waitError("fn", "input a is older than 1s")
	r.send("src", "temp", "", 2)
	r.waitValue("fn", "r", "0", 3)

	// an old key leaves a set, and an optional input becomes None
	r.function(client.Function{ID: "set", Script: `
out.n = len(temps)
out.none = a == None
`,
		InputNode: m{"temps": "src", "a": "src"}, InputType: m{"temps": "zone", "a": "one"},
		InputKey: m{"temps": "*"}, InputMaxAge: map[string]float64{"temps": 1, "a": 1},
		InputOptional: map[string]bool{"a": true},
		OutputNode:    m{"n": "self", "none": "self"}})
	r.waitError("set", "input temps has no value")
	r.send("src", "one", "", 1)
	r.send("src", "zone", "x", 1)
	r.waitValue("set", "none", "0", 0)
	time.Sleep(400 * time.Millisecond)
	r.send("src", "zone", "y", 1)
	r.waitValue("set", "n", "0", 2)
	r.waitValue("set", "n", "0", 1)
	r.waitValue("set", "none", "0", 1)
	r.waitError("set", "input temps is older than 1s")
}

// An output is memory: a script reads what it set in the last run, or what
// someone else wrote since, and a restarted function continues from it
func TestFunctionMemory(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.send("src", "temp", "", 1)
	r.function(client.Function{Script: "out.total += a\nout.at = now if out.at == None else out.at",
		InputNode: m{"a": "src"}, InputType: m{"a": "temp"},
		OutputNode:    m{"total": "self", "at": "self"},
		OutputInitial: map[string]float64{"total": 100}})
	r.waitValue("fn", "total", "0", 101)
	at := r.point("fn", "at", "0")
	if v, err := at.ValueTime(); err != nil || time.Since(v) > time.Minute {
		t.Errorf("at: got %v, %v", at, err)
	}

	// a write to an output does not cause a run
	r.send("fn", "total", "", 0)
	time.Sleep(300 * time.Millisecond)
	r.waitValue("fn", "total", "0", 0)
	r.send("src", "temp", "", 5)
	r.waitValue("fn", "total", "0", 5)

	// disabling and enabling it starts it again, which also runs it
	r.send("fn", data.PointTypeDisabled, "", 1)
	time.Sleep(300 * time.Millisecond)
	r.send("src", "temp", "", 7)
	time.Sleep(200 * time.Millisecond)
	r.waitValue("fn", "total", "0", 5)
	r.send("fn", data.PointTypeDisabled, "", 0)
	r.waitValue("fn", "total", "0", 12)
	if p := r.point("fn", "at", "0"); string(p.Data) != string(at.Data) {
		t.Errorf("at changed from %v to %v", at, p)
	}
}

// A time is a kind of point, so a script reads one from another node as a
// time, and one it assigns is stored and read back to the nanosecond
func TestFunctionTime(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	started := time.Date(2026, 12, 30, 8, 0, 35, 123456789, time.UTC)
	r.set("src", data.NewPointTime("started", "", started))
	r.function(client.Function{
		Script: "out.copy = started\nout.later = started + 90 * time.second\n" +
			"out.same = out.copy == None or out.copy == started",
		InputNode: m{"started": "src"}, InputType: m{"started": "started"},
		OutputNode: m{"copy": "self", "later": "self", "same": "self"}})
	r.waitValue("fn", "same", "0", 1)

	for typ, want := range map[string]time.Time{"copy": started, "later": started.Add(90 * time.Second)} {
		p := r.point("fn", typ, "0")
		if got, err := p.ValueTime(); err != nil || !got.Equal(want) {
			t.Errorf("%v: got %v, %v, want %v", typ, p, err, want)
		}
	}

	// the second run compares the stored time with the input
	r.send("fn", data.PointTypeDisabled, "", 1)
	time.Sleep(300 * time.Millisecond)
	r.send("fn", data.PointTypeDisabled, "", 0)
	time.Sleep(500 * time.Millisecond)
	if e := r.fnError("fn"); e != "" {
		t.Error(e)
	}
	r.waitValue("fn", "same", "0", 1)
}

// What held and rising remember is stored on the function, so a restart
// continues: the start is not counted again, and the time already held counts
func TestFunctionRemembers(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.send("src", "temp", "", 1)
	r.function(client.Function{Period: 0.1,
		Script:    "out.starts += rising(\"on\", a > 0)\nout.alarm = held(\"high\", a > 0, 300 * time.millisecond)",
		InputNode: m{"a": "src"}, InputType: m{"a": "temp"},
		OutputNode: m{"starts": "self", "alarm": "self"}, OutputInitial: map[string]float64{"starts": 0}})
	r.waitValue("fn", "starts", "0", 1)
	r.waitValue("fn", "alarm", "0", 1)

	since := r.point("fn", data.PointTypeFunctionState, "high")
	if v, err := since.ValueTime(); err != nil || time.Since(v) > time.Minute {
		t.Errorf("held remembers %v, %v", since, err)
	}
	if p := r.point("fn", data.PointTypeFunctionState, "on"); p.Val() != 1 {
		t.Errorf("rising remembers %v", p)
	}

	r.send("fn", data.PointTypeDisabled, "", 1)
	time.Sleep(300 * time.Millisecond)
	r.send("fn", data.PointTypeDisabled, "", 0)
	time.Sleep(500 * time.Millisecond)
	if e := r.fnError("fn"); e != "" {
		t.Error(e)
	}
	r.waitValue("fn", "starts", "0", 1)
	r.waitValue("fn", "alarm", "0", 1)
	if p := r.point("fn", data.PointTypeFunctionState, "high"); string(p.Data) != string(since.Data) {
		t.Errorf("the start of the alarm changed from %v to %v", since, p)
	}

	r.send("src", "temp", "", 0)
	r.waitValue("fn", "alarm", "0", 0)
	r.send("src", "temp", "", 2)
	r.waitValue("fn", "starts", "0", 2)
	r.waitValue("fn", "alarm", "0", 1)

	// the count is an output, so someone else can set it back
	r.send("fn", "starts", "", 0)
	r.send("src", "temp", "", 0)
	r.waitValue("fn", "alarm", "0", 0)
	r.send("src", "temp", "", 3)
	r.waitValue("fn", "starts", "0", 1)
}

func TestFunctionInterval(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.send("src", "temp", "", 1)
	res := r.watch("src", "fn")
	r.function(client.Function{Script: "out.r = a + 1", MinInterval: 1,
		InputNode: m{"a": "src"}, InputType: m{"a": "temp"},
		OutputNode: m{"r": "src"}, OutputType: m{"r": "result"}, OutputKey: m{"r": "0"}})
	r.expect(res, "result", "0", 2)

	// changes within the interval give one result, for the last of them
	for v := 2.0; v <= 5; v++ {
		r.send("src", "temp", "", v)
	}
	r.expectNone(res)
	r.expect(res, "result", "0", 6)
	r.expectNone(res)
}

func TestFunctionRefused(t *testing.T) {
	r := newFnRig(t)
	for _, g := range []string{"g1", "g2"} {
		sendScopeNode(t, r.nc, client.Group{ID: g, Parent: r.root.ID, Description: g})
	}
	r.variable("inside", "g1")
	r.variable("outside", "g2")
	r.variable("dst", "g1")
	copies := r.watch("dst", "fn")
	r.send("outside", "temp", "", 1)

	r.function(client.Function{Parent: "g1", Script: "out.r = a",
		InputNode: m{"a": "outside"}, InputType: m{"a": "temp"},
		OutputNode: m{"r": "dst"}, OutputType: m{"r": "temp"}})
	r.waitError("fn", "input a refused")
	r.send("outside", "temp", "", 2)
	r.expectNone(copies)

	// moving the node within reach starts the function
	if err := client.MoveNode(r.nc, "outside", "g2", "g1", "test"); err != nil {
		t.Fatal(err)
	}
	r.expect(copies, "temp", "0", 2)
	r.waitError("fn", "")

	// and moving it away again stops it
	if err := client.MoveNode(r.nc, "outside", "g1", "g2", "test"); err != nil {
		t.Fatal(err)
	}
	r.waitError("fn", "input a refused")
	r.send("outside", "temp", "", 3)
	r.expectNone(copies)

	r.set("fn", data.NewPointString(data.PointTypeInputNode, "a", "inside"))
	r.waitError("fn", "input a has no value")
	r.set("fn", data.NewPointString(data.PointTypeInputType, "a", data.PointTypePass))
	r.waitError("fn", "credential")
	r.set("fn", data.NewPointString(data.PointTypeInputType, "a", "temp"))
	r.set("fn", data.NewPointString(data.PointTypeOutputNode, "r", "outside"))
	r.waitError("fn", "output r refused")
}

// A sample may be limited by a policy, and a setting is always stored
func TestFunctionStored(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	r.send("src", "temp", "", 1)
	setPolicy(t, r.nc, "dst", "0", "none")
	r.function(client.Function{Script: "out.a = x\nout.b = x",
		InputNode: m{"x": "src"}, InputType: m{"x": "temp"},
		OutputNode: m{"a": "dst", "b": "dst"}, OutputType: m{"a": "sampled", "b": "setting"},
		OutputSetting: map[string]bool{"b": true}})
	for v := 2.0; v <= 5; v++ {
		r.waitValue("dst", "setting", "0", v-1)
		r.send("src", "temp", "", v)
	}
	r.waitValue("dst", "setting", "0", 5)
	n := func(typ string) int { return len(storedPoints(t, r.nc, r.root.ID, r.root.ID, "dst", typ)) }
	if n("setting") != 5 || n("sampled") != 0 {
		t.Errorf("stored %v settings and %v samples, want 5 and 0", n("setting"), n("sampled"))
	}
}

// A mirrored function runs once
func TestFunctionMirrored(t *testing.T) {
	r := newFnRig(t)
	sendScopeNode(t, r.nc, client.Group{ID: "g", Parent: r.root.ID, Description: "g"})
	r.variable("src", r.root.ID)
	r.send("src", "temp", "", 1)
	r.function(client.Function{Script: "out.total += a",
		InputNode: m{"a": "src"}, InputType: m{"a": "temp"},
		OutputNode: m{"total": "self"}, OutputInitial: map[string]float64{"total": 0}})
	r.waitValue("fn", "total", "0", 1)
	if err := client.MirrorNode(r.nc, "fn", r.root.ID, "g", "test"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	before := r.point("fn", "total", "0").Val()
	r.send("src", "temp", "", 10)
	r.waitValue("fn", "total", "0", before+10)
	time.Sleep(300 * time.Millisecond)
	r.waitValue("fn", "total", "0", before+10)
}

// Functions can use each other's results, but not in a loop
func TestFunctionLoops(t *testing.T) {
	r := newFnRig(t)
	r.variable("src", r.root.ID)
	r.send("src", "temp", "", 1)

	add := func(id, node, typ string) client.Function {
		return client.Function{ID: id, Script: "out.r = a + 1",
			InputNode: m{"a": node}, InputType: m{"a": typ}, OutputNode: m{"r": "self"}}
	}
	r.function(add("a", "src", "temp"))
	r.function(add("b", "a", "r"))
	r.function(add("c", "b", "r"))
	r.waitValue("c", "r", "0", 4)

	// an edit closes the loop, and each of the three says so
	r.set("a", data.NewPointString(data.PointTypeInputType, "a", "r"))
	r.set("a", data.NewPointString(data.PointTypeInputNode, "a", "c"))
	r.waitError("a", "functions form a loop: a > b > c > a")
	r.waitError("b", "functions form a loop: b > c > a > b")
	r.waitError("c", "functions form a loop")

	// and another edit opens it
	r.set("a", data.NewPointString(data.PointTypeInputNode, "a", "src"))
	r.set("a", data.NewPointString(data.PointTypeInputType, "a", "temp"))
	r.waitError("a", "")
	r.waitError("b", "")
	r.send("src", "temp", "", 10)
	r.waitValue("c", "r", "0", 13)
}

// A loop through something other than a function is not found, so the shortest
// time between runs has to hold it
func TestFunctionHiddenLoop(t *testing.T) {
	r := newFnRig(t)
	r.variable("v", r.root.ID)
	r.variable("w", r.root.ID)
	r.send("w", "temp", "", 0)
	r.function(client.Function{Script: "out.r = a + 1",
		InputNode: m{"a": "w"}, InputType: m{"a": "temp"},
		OutputNode: m{"r": "v"}, OutputType: m{"r": "temp"}})

	// stands in for the rule or MCU that sends the value back
	sub, err := r.nc.Subscribe("up.v.v.temp.*", func(msg *nats.Msg) {
		pts, err := data.DecodePoints(msg.Data)
		if err != nil || len(pts) == 0 {
			return
		}
		p := data.NewPointFloat("temp", "0", pts[0].Val())
		p.Time = time.Now()
		p.Origin = "echo"
		_ = client.SendNodePoint(r.nc, "w", p, false)
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	_ = sub.Unsubscribe()
	if n := r.point("v", "temp", "0").Val(); n < 2 || n > 110 {
		t.Errorf("the loop ran %v times in a second, want at most 100", n)
	}
}
