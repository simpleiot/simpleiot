package store

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/store/record"
)

// recordRig drives a store's recording policies with a clock the test sets
type recordRig struct {
	t    *testing.T
	db   *DbJetStream
	root string
	now  time.Time
}

const sampleHeader = data.PointValueRecordSample

func newRecordRig(t *testing.T) *recordRig {
	t.Helper()
	db, cleanup := newTestJsDb(t)
	t.Cleanup(cleanup)
	r := &recordRig{t: t, db: db, root: db.rootNodeID(), now: time.Now()}
	db.rec.now = func() time.Time { return r.now }
	return r
}

func (r *recordRig) edge(id, parent, typ string, extra ...data.Point) {
	r.t.Helper()
	err := r.db.edgePoints(id, parent, append(data.Points{
		data.NewPointFloat(data.PointTypeTombstone, "", 0),
		data.NewPointString(data.PointTypeNodeType, "", typ),
	}, extra...))
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *recordRig) deleteEdge(id, parent string) {
	r.t.Helper()
	p := data.NewPointFloat(data.PointTypeTombstone, "", 1)
	p.Time = time.Now().Add(time.Second)
	if err := r.db.edgePoints(id, parent, data.Points{p}); err != nil {
		r.t.Fatal(err)
	}
}

// tick moves the clock and lets held samples be stored
func (r *recordRig) tick(d time.Duration) {
	r.now = r.now.Add(d)
	r.db.recordSweep(r.now, false)
}

func (r *recordRig) sendPoint(id string, p data.Point, header string) {
	r.t.Helper()
	r.now = r.now.Add(time.Millisecond)
	if p.Time.IsZero() {
		p.Time = r.now
	}
	if err := r.db.recordNodePoints(id, data.Points{p}, header); err != nil {
		r.t.Fatal(err)
	}
}

func (r *recordRig) sample(id, typ string, v float64) {
	r.t.Helper()
	r.sendPoint(id, data.NewPointFloat(typ, "", v), sampleHeader)
}

func (r *recordRig) set(id, typ string, v float64) {
	r.t.Helper()
	r.sendPoint(id, data.NewPointFloat(typ, "", v), "")
}

func (r *recordRig) policy(id, typ, policy string) {
	r.t.Helper()
	r.sendPoint(id, data.NewPointString(data.PointTypeRecordPolicy, typ, policy), "")
}

func (r *recordRig) period(id, typ string, sec float64) {
	r.t.Helper()
	r.sendPoint(id, data.NewPointFloat(data.PointTypeRecordPeriod, typ, sec), "")
}

// history returns the values stored for a point in a boundary, oldest first
func (r *recordRig) history(boundary, id, typ string) []float64 {
	r.t.Helper()
	ctx := context.Background()
	s, err := r.db.js.Stream(ctx, streamName(boundary, r.root))
	if err != nil {
		r.t.Fatal(err)
	}
	subject := nodePointSubject(boundary, r.root, id, typ, "")
	var ret []float64
	seq := uint64(1)
	for {
		msg, err := s.GetMsg(ctx, seq, jetstream.WithGetMsgSubject(subject))
		if err != nil {
			return ret
		}
		pts, err := data.DecodePoints(msg.Data)
		if err != nil {
			r.t.Fatal(err)
		}
		ret = append(ret, pts[0].Val())
		seq = msg.Sequence + 1
	}
}

func (r *recordRig) expect(id, typ string, want ...float64) {
	r.t.Helper()
	r.expectIn(r.root, id, typ, want...)
}

func (r *recordRig) expectIn(boundary, id, typ string, want ...float64) {
	r.t.Helper()
	got := r.history(boundary, id, typ)
	if fmt.Sprint(got) != fmt.Sprint(append([]float64(nil), want...)) {
		r.t.Fatalf("%v.%v stored %v, want %v", id, typ, got, want)
	}
}

// state returns a point's value in the state stream
func (r *recordRig) state(id, typ string) (float64, bool) {
	r.t.Helper()
	ctx := context.Background()
	s, err := r.db.js.Stream(ctx, client.StateStreamName(r.root, r.root))
	if err != nil {
		r.t.Fatal(err)
	}
	msg, err := s.GetLastMsgForSubject(ctx,
		client.StateSubject(nodePointSubject(r.root, r.root, id, typ, "")))
	if err != nil {
		return 0, false
	}
	pts, err := data.DecodePoints(msg.Data)
	if err != nil {
		r.t.Fatal(err)
	}
	return pts[0].Val(), true
}

// waitState waits for the NATS server to copy a value to the state stream
func (r *recordRig) waitState(id, typ string, want float64) {
	r.t.Helper()
	for start := time.Now(); time.Since(start) < 5*time.Second; time.Sleep(10 * time.Millisecond) {
		if v, ok := r.state(id, typ); ok && v == want {
			return
		}
	}
	r.t.Fatalf("timeout waiting for %v.%v = %v in the state stream", id, typ, want)
}

func (r *recordRig) current(id, typ string) float64 {
	r.t.Helper()
	p, ok := r.db.cachedNodePoints(id).Find(typ, "")
	if !ok {
		r.t.Fatalf("node %v has no %v point", id, typ)
	}
	return p.Val()
}

// Without a policy, samples keep their shape and settings are all stored
func TestRecordNoPolicy(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	for range 3 {
		r.sample("n", "temp", 1)
		r.set("n", "setpoint", 5)
	}
	r.expect("n", "temp", 1)
	r.expect("n", "setpoint", 5, 5, 5)
	r.sample("n", "temp", 9)
	r.expect("n", "temp", 1, 1, 9)

	// one sample is stored after 10 minutes
	r.sample("n", "temp", 9)
	r.tick(9 * time.Minute)
	r.expect("n", "temp", 1, 1, 9)
	r.tick(time.Minute)
	r.expect("n", "temp", 1, 1, 9, 9)

	// the root can turn this off for the whole instance
	r.policy(r.root, "", "all")
	r.sample("n", "temp", 9)
	r.sample("n", "temp", 9)
	r.expect("n", "temp", 1, 1, 9, 9, 9, 9)
	r.sample("n", "other", 1)
	r.sample("n", "other", 1)
	r.expect("n", "other", 1, 1)
}

func TestRecordInherited(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("io", "g", data.NodeTypeModbusIO)
	r.edge("var", "g", data.NodeTypeVariable)
	r.policy("g", "value", "period")

	// a reading is limited, to the default period, and a setpoint of the
	// same type is stored at once
	for i := range 4 {
		r.sample("io", "value", float64(i))
		r.set("var", "value", float64(i))
	}
	r.expect("io", "value", 0)
	r.expect("var", "value", 0, 1, 2, 3)
	if v := r.current("io", "value"); v != 3 {
		t.Errorf("current value %v, want 3", v)
	}

	// the average is stored when the period ends, without a newer sample
	r.tick(58 * time.Second)
	r.expect("io", "value", 0)
	r.tick(2 * time.Second)
	r.expect("io", "value", 0, 2)

	// a node declaring its type as samples follows the inherited policy
	r.policy("var", "value", "sample")
	r.set("var", "value", 4)
	r.set("var", "value", 5)
	r.expect("var", "value", 0, 1, 2, 3, 4)
}

func TestRecordDefaultAndNamed(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	r.policy("n", "", "none")
	r.policy("n", "temp", "change")
	r.sendPoint("n", data.NewPointFloat(data.PointTypeRecordMinChange, "temp", 5), "")

	r.sample("n", "fan", 1)
	r.set("n", "mode", 1)
	for _, v := range []float64{10, 12, 14, 15, 16} {
		r.sample("n", "temp", v)
	}
	r.expect("n", "fan")
	r.expect("n", "mode", 1)
	r.expect("n", "temp", 10, 15)

	// a named type applies to unmarked points as well
	r.set("n", "temp", 17)
	r.expect("n", "temp", 10, 15)

	// and all, on an MCU's setting, stores it at once under a default
	r.policy("n", "fanSet", "all")
	r.sample("n", "fanSet", 1)
	r.sample("n", "fanSet", 2)
	r.expect("n", "fanSet", 1, 2)

	// recording settings are stored under any policy
	r.policy("n", data.PointTypeRecordPolicy, "none")
	r.policy("n", "x", "all")
	if got := r.history(r.root, "n", data.PointTypeRecordPolicy); len(got) != 1 {
		t.Errorf("default policy point stored %v times", len(got))
	}
}

func TestRecordHeader(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	r.policy("n", "none", "none")
	r.policy("n", "all", "all")
	p := func(typ string) data.Point { return data.NewPointFloat(typ, "", 1) }
	r.sendPoint("n", p("none"), "all")
	r.sendPoint("n", p("all"), "none")
	r.sendPoint("n", p("plain"), "none")
	r.sendPoint("n", p("other"), "bogus")
	r.expect("n", "none", 1)
	r.expect("n", "all")
	r.expect("n", "plain")
	r.expect("n", "other", 1)
	if r.current("n", "plain") != 1 {
		t.Error("a point that is not stored should be the current value")
	}

	del := p("none")
	del.Tombstone = 1
	r.sendPoint("n", del, "none")
	if got := r.history(r.root, "n", "none"); len(got) != 2 {
		t.Error("a deleted point should be stored")
	}
}

func TestRecordSettingEndsHold(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("n", "g", "variable")
	r.policy("g", "", "period")
	r.sample("n", "value", 1)
	r.sample("n", "value", 2)
	r.set("n", "value", 3)
	r.tick(2 * time.Minute)
	r.expect("n", "value", 1, 3)

	// so does a point from another instance, which is not written here
	r.sample("n", "value", 4)
	r.sample("n", "value", 5)
	remote := data.NewPointFloat("value", "", 6)
	remote.Time = r.now.Add(time.Millisecond)
	r.db.mergeRemoteNodePoints("n", data.Points{remote}, "upstream")
	r.tick(2 * time.Minute)
	r.expect("n", "value", 1, 3, 4)
	if v := r.current("n", "value"); v != 6 {
		t.Errorf("current value %v, want 6", v)
	}
}

func TestRecordPeriodSettings(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("n", "g", "variable")
	// the period comes from the node that supplies the policy
	r.policy("g", "", "period")
	r.period("g", "", 10)
	r.period("g", "fast", 2)
	r.period("n", "", 1000)
	for _, typ := range []string{"slow", "fast"} {
		r.sample("n", typ, 1)
		r.sample("n", typ, 2)
	}
	r.tick(3 * time.Second)
	r.expect("n", "fast", 1, 2)
	r.expect("n", "slow", 1)
	r.tick(8 * time.Second)
	r.expect("n", "slow", 1, 2)
}

// period stores averages of readings, and leaves settings and the current value
// as they were sent
func TestRecordPeriodAverage(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("n", "g", "variable")
	r.policy("g", "", "period")
	r.period("g", "", 60)
	r.policy("n", "setpoint", "period")
	r.policy("n", "ext", "sample")

	for _, v := range []float64{10, 1, 2, 6} {
		r.sample("n", "temp", v)
		r.set("n", "setpoint", v)
		r.set("n", "ext", v)
	}
	r.tick(time.Minute)
	r.expect("n", "temp", 10, 3)
	r.expect("n", "ext", 10, 3)
	r.expect("n", "setpoint", 10, 6)
	if v := r.current("n", "temp"); v != 6 {
		t.Errorf("current value %v, want 6", v)
	}

	// a clean shutdown stores the average so far
	r.sample("n", "temp", 4)
	r.sample("n", "temp", 8)
	r.db.recordSweep(r.now, true)
	r.expect("n", "temp", 10, 3, 6)
}

func TestRecordNotOwned(t *testing.T) {
	r := newRecordRig(t)
	r.edge("dev", r.root, data.NodeTypeDevice)
	r.edge("n", "dev", "variable")
	r.policy(r.root, "", "none")
	r.policy("n", "value", "none")
	r.sample("n", "value", 1)
	r.sendPoint("n", data.NewPointFloat("value", "", 2), "none")
	r.expectIn("dev", "n", "value", 1, 2)
}

func TestRecordPolicyAndTreeChanges(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g1", r.root, data.NodeTypeGroup)
	r.edge("g2", r.root, data.NodeTypeGroup)
	r.edge("n", "g1", "variable")
	r.policy("g1", "", "period")
	r.sample("n", "value", 1)
	r.sample("n", "value", 2)

	// removing the policy stores the held sample first
	r.policy("g1", "", "all")
	r.sample("n", "value", 3)
	r.expect("n", "value", 1, 2, 3)

	// none discards it
	r.policy("g1", "", "period")
	r.sample("n", "value", 4)
	r.sample("n", "value", 5)
	r.policy("g1", "", "none")
	r.tick(2 * time.Minute)
	r.expect("n", "value", 1, 2, 3, 4)
	if n := r.db.rec.count(); n != 0 {
		t.Errorf("%v filters left after the policy changed", n)
	}

	// moving the node away from the policy takes effect at once, and a
	// mirror under it has none
	r.edge("n", "g2", "variable")
	r.deleteEdge("n", "g1")
	r.edge("n", "g1", "variable", data.NewPointFloat(data.PointTypeMirror, "", 1))
	r.sample("n", "value", 6)
	r.sample("n", "value", 7)
	r.expect("n", "value", 1, 2, 3, 4, 6, 7)
}

func TestRecordNodeDeletedAndQuiet(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	r.policy("n", "", "period")
	r.sample("n", "value", 1)
	r.sample("n", "value", 2)
	r.deleteEdge("n", r.root)
	r.tick(time.Second)
	r.expect("n", "value", 1, 2)
	if n := r.db.rec.count(); n != 0 {
		t.Errorf("%v filters left after the node was deleted", n)
	}

	r.edge("m", r.root, "variable")
	r.policy("m", "", "period")
	r.sample("m", "value", 1)
	r.tick(2 * time.Minute)
	if n := r.db.rec.count(); n != 1 {
		t.Errorf("filter dropped after two periods")
	}
	r.tick(5 * time.Minute)
	if n := r.db.rec.count(); n != 0 {
		t.Errorf("%v filters left after the point went quiet", n)
	}
}

func TestRecordConflict(t *testing.T) {
	r := newRecordRig(t)
	r.edge("b", r.root, data.NodeTypeGroup)
	r.edge("a", r.root, data.NodeTypeGroup)
	r.edge("n", "b", "variable")
	r.edge("n", "a", "variable")
	r.policy("b", "", "all")
	r.policy("a", "", "none")

	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	r.sample("n", "value", 1)
	r.sample("n", "other", 1)
	r.policy("b", "", "period")
	r.sample("n", "value", 2)
	log.SetOutput(os.Stderr)

	r.expect("n", "value")
	if n := strings.Count(buf.String(), "inherits a recording policy from both"); n != 1 {
		t.Errorf("conflict logged %v times, want 1:\n%v", n, buf.String())
	}
}

// Field mode stores every point of a node and those below it, over any policy,
// for 15 minutes
func TestRecordFieldMode(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("n", "g", "variable")
	r.edge("other", r.root, "variable")
	r.policy("n", "off", "none")

	send := func() {
		for _, id := range []string{"n", "other"} {
			r.sample(id, "temp", 1)
			r.sample(id, "off", 1)
			r.sendPoint(id, data.NewPointFloat("fix", "", 1), data.PointValueRecordNone)
		}
	}
	count := func(id, typ string, want int) {
		t.Helper()
		if got := len(r.history(r.root, id, typ)); got != want {
			t.Errorf("%v.%v: stored %v, want %v", id, typ, got, want)
		}
	}
	send()
	send()
	count("n", "temp", 1)

	r.set("g", data.PointTypeFieldMode, 1)
	send()
	send()
	count("n", "temp", 3)
	count("n", "off", 2)
	count("n", "fix", 2)
	count("other", "temp", 1)
	count("other", "fix", 0)

	r.now = r.now.Add(14 * time.Minute)
	send()
	count("n", "off", 3)
	r.now = r.now.Add(time.Minute)
	send()
	send()
	count("n", "off", 3)
	count("n", "fix", 3)

	// turned on by a clock that is ahead, and turned off
	p := data.NewPointFloat(data.PointTypeFieldMode, "", 1)
	p.Time = r.now.Add(24 * time.Hour)
	r.sendPoint("g", p, "")
	send()
	count("n", "off", 4)
	r.now = r.now.Add(15 * time.Minute)
	send()
	count("n", "off", 4)
	p.Time = p.Time.Add(time.Minute)
	r.sendPoint("g", p, "")
	send()
	count("n", "off", 5)
	p.PutFloat(0)
	p.Time = p.Time.Add(time.Minute)
	r.sendPoint("g", p, "")
	send()
	count("n", "off", 5)
	if n := len(r.db.rec.fieldModes); n != 0 {
		t.Errorf("%v nodes still in field mode", n)
	}
}

// Moving a node to another device's boundary copies what was stored, not a
// value that was only passed on.
func TestRecordMigrate(t *testing.T) {
	r := newRecordRig(t)
	r.edge("dev", r.root, data.NodeTypeDevice)
	r.edge("n", r.root, "variable")
	r.sample("n", "value", 1)
	r.sample("n", "kept", 7)
	r.sendPoint("n", data.NewPointFloat("value", "", 2), "none")
	r.sendPoint("n", data.NewPointFloat("never", "", 3), "none")

	r.edge("n", "dev", "variable")
	r.deleteEdge("n", r.root)
	r.expectIn("dev", "n", "kept", 7)
	r.expectIn("dev", "n", "value", 1)
	r.expectIn("dev", "n", "never")
	r.expect("n", "value")
}

func TestRecordRestart(t *testing.T) {
	r := newRecordRig(t)
	r.edge("g", r.root, data.NodeTypeGroup)
	r.edge("n", "g", "variable")
	r.policy("g", "", "period")
	r.set("n", "kept", 1)
	r.sample("n", "value", 1)
	r.sample("n", "value", 2)
	r.sample("n", "value", 3)

	// a clean shutdown stores what is held
	r.db.recordSweep(r.now, true)
	r.expect("n", "value", 1, 2.5)
	r.waitState("n", "value", 2.5)

	db, err := NewJetStreamDb(r.db.nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	r.db = db
	db.rec.now = func() time.Time { return r.now }

	// the caches fill on demand, so a policy or a point that is not in them
	// has to be read before a decision is made
	db.pointMu.Lock()
	db.pointCache = map[string]data.Points{}
	db.pointMu.Unlock()

	r.sendPoint("n", data.NewPointFloat("extra", "", 1), "none")
	if r.current("n", "kept") != 1 || r.current("n", "value") != 2.5 {
		t.Error("the node lost its stored points")
	}
	r.sample("n", "value", 4)
	r.sample("n", "value", 5)
	r.expect("n", "value", 1, 2.5, 4)
}

func TestRecordStateStream(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	r.policy("n", "copy", "none")
	r.sample("n", "copy", 1)

	// one that is stored, to know the state stream has caught up
	r.sample("n", "stored", 1)
	r.waitState("n", "stored", 1)
	if _, ok := r.state("n", "copy"); ok {
		t.Error("a point with policy none is in the state stream")
	}
}

// A peak is stored late, with its own time, and the newest sample stays the
// current value, including after a restart.
func TestRecordSlope(t *testing.T) {
	r := newRecordRig(t)
	r.edge("n", r.root, "variable")
	r.policy("n", "", "slope")
	r.sendPoint("n", data.NewPointFloat(data.PointTypeRecordMinChange, "", 3), "")
	r.period("n", "", 240)
	for _, v := range []float64{10, 12, 14, 16, 15, 12} {
		r.now = r.now.Add(5 * time.Second)
		r.sample("n", "temp", v)
	}
	r.expect("n", "temp", 10, 16, 12)
	if v := r.current("n", "temp"); v != 12 {
		t.Errorf("current value %v, want 12", v)
	}
	r.waitState("n", "temp", 12)

	db, err := NewJetStreamDb(r.db.nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	r.db = db
	if v := r.current("n", "temp"); v != 12 {
		t.Errorf("current value %v after a restart, want 12", v)
	}
}

// TestRecordMemory reports the memory 10,000 filters take. About 1 MB is
// expected without the state of the slope filter.
func TestRecordMemory(t *testing.T) {
	heap := func() uint64 {
		// twice, so what earlier tests left behind is gone
		runtime.GC()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}

	for _, c := range []struct {
		mode  record.Mode
		limit int64
	}{{record.Change, 1.5e6}, {record.Slope, 4e6}} {
		used := recordMemory(newRecorder(), heap, c.mode)
		t.Logf("10000 filters of mode %v use %v kB", c.mode, used/1000)
		if used > c.limit {
			t.Errorf("filters of mode %v use %v bytes", c.mode, used)
		}
	}
}

func recordMemory(r *recorder, heap func() uint64, mode record.Mode) int64 {
	const points = 10000
	keys := make([]pointID, 100)
	for i := range keys {
		keys[i] = pointID{"temp", fmt.Sprint(i)}
	}
	ids := make([]string, points/len(keys))
	for i := range ids {
		ids[i] = fmt.Sprint("node", i)
	}

	now := time.Now()
	p := data.NewPointFloat("temp", "", 1)
	p.Time = now
	settings := record.Settings{Mode: mode, Period: time.Hour}

	before := heap()
	for _, id := range ids {
		for _, k := range keys {
			var e recordEntry
			e.filter.Add(settings, p, now)
			r.put(id, k, e)
		}
	}
	used := int64(heap()) - int64(before)
	runtime.KeepAlive(ids)
	runtime.KeepAlive(keys)
	runtime.KeepAlive(r)
	return used
}

func BenchmarkRecordNodePoints(b *testing.B) {
	for _, c := range []struct{ name, policy string }{
		{"NoPolicy", ""}, {"All", "all"}, {"Period", "period"}, {"Slope", "slope"}, {"None", "none"},
	} {
		b.Run(c.name, func(b *testing.B) {
			ns, nc := newTestNatsServer(b, b.TempDir())
			defer ns.Shutdown()
			defer nc.Close()
			db, err := NewJetStreamDb(nc, "", JsConfig{})
			if err != nil {
				b.Fatal(err)
			}
			if c.policy != "" {
				err = db.nodePoints(db.rootNodeID(), data.Points{
					data.NewPointString(data.PointTypeRecordPolicy, "", c.policy)})
				if err != nil {
					b.Fatal(err)
				}
			}
			p := data.NewPointFloat("temp", "", 1)
			p.Time = time.Now()
			b.ResetTimer()
			for b.Loop() {
				p.Time = p.Time.Add(time.Microsecond)
				if err := db.recordNodePoints(db.rootNodeID(), data.Points{p}, sampleHeader); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
