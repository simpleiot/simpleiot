package client_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/server"
)

// storedPoints returns the values in one of an instance's history streams for
// a point, oldest first. typ may name one key, as type.key.
func storedPoints(t *testing.T, nc *nats.Conn, boundary, origin, id, typ string) []float64 {
	t.Helper()
	var ret []float64
	for _, p := range storedHistory(t, nc, boundary, origin, id, typ) {
		ret = append(ret, p.Val())
	}
	return ret
}

// storedHistory is storedPoints for the whole points
func storedHistory(t *testing.T, nc *nats.Conn, boundary, origin, id, typ string) data.Points {
	t.Helper()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := js.Stream(ctx, client.HistoryStreamName(boundary, origin))
	if err != nil {
		return nil
	}
	var ret data.Points
	if !strings.Contains(typ, ".") {
		typ += ".*"
	}
	subject := "inst." + boundary + "." + origin + "." + id + ".p." + typ
	for seq := uint64(1); ; {
		msg, err := s.GetMsg(ctx, seq, jetstream.WithGetMsgSubject(subject))
		if err != nil {
			return ret
		}
		pts, err := data.DecodePoints(msg.Data)
		if err != nil {
			t.Fatal(err)
		}
		ret = append(ret, pts[0])
		seq = msg.Sequence + 1
	}
}

func setPolicy(t *testing.T, nc *nats.Conn, id, typ, policy string) {
	t.Helper()
	p := data.NewPointString(data.PointTypeRecordPolicy, typ, policy)
	p.Time = time.Now()
	p.Origin = "test"
	if err := client.SendNodePoint(nc, id, p, true); err != nil {
		t.Fatal(err)
	}
}

func sendSample(t *testing.T, nc *nats.Conn, id, typ string, v float64) {
	t.Helper()
	p := data.NewPointFloat(typ, "", v)
	p.Time = time.Now()
	if err := client.SendSamples(nc, id, nil, data.Points{p}, true); err != nil {
		t.Fatal(err)
	}
}

// Every point is marked as a sample but those tagged as configuration, for a
// client's own struct, a child's, and types with no field.
func TestSendSamples(t *testing.T) {
	nc, _, stop := scopeTestServer(t)
	defer stop()

	headers := make(chan [2]string, 10)
	sub, err := nc.Subscribe("p.sampled.*.*", func(msg *nats.Msg) {
		pts, err := data.DecodePoints(msg.Data)
		if err == nil && len(pts) > 0 {
			headers <- [2]string{pts[0].Type, msg.Header.Get(client.RecordPolicyHeader)}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	next := func() [2]string {
		select {
		case h := <-headers:
			return h
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for a point")
		}
		return [2]string{}
	}

	for _, config := range []any{client.Modbus{}, &client.Modbus{}, client.ModbusIo{}} {
		err := client.SendSamples(nc, "sampled", config, data.Points{
			data.NewPointFloat(data.PointTypeErrorCount, "", 0),
			data.NewPointFloat(data.PointTypeErrorCountReset, "", 0),
			data.NewPointFloat("notAField", "", 0),
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range [][2]string{
			{data.PointTypeErrorCount, "sample"},
			{data.PointTypeErrorCountReset, ""},
			{"notAField", "sample"},
		} {
			if got := next(); got != want {
				t.Errorf("%T: got %v, want %v", config, got, want)
			}
		}
	}

	err = client.SendNodePointsPolicy(nc, "sampled", "none",
		data.Points{data.NewPointFloat("latitude", "", 1)}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := next(); got != [2]string{"latitude", "none"} {
		t.Errorf("got %v", got)
	}
}

// A point that is not stored reaches clients through every place the node
// sits, and what a user writes is stored among the client's samples.
func TestRecordLivePoints(t *testing.T) {
	nc, root, stop := scopeTestServer(t)
	defer stop()

	for _, id := range []string{"g1", "g2"} {
		sendScopeNode(t, nc, client.Group{ID: id, Parent: root.ID, Description: id})
	}
	sendScopeNode(t, nc, client.Variable{ID: "v", Parent: "g1", Description: "v"})
	if err := client.MirrorNode(nc, "v", "g1", "g2", "test"); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, nc, "g1", "", "none")

	seen := make(chan string, 20)
	for _, g := range []string{"g1", "g2"} {
		sub, err := nc.Subscribe("up."+g+".v.temp.*", func(*nats.Msg) { seen <- g })
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sub.Unsubscribe() }()
	}
	if err := nc.Flush(); err != nil {
		t.Fatal(err)
	}

	sendSample(t, nc, "v", "temp", 1)
	got := map[string]bool{}
	for range 2 {
		select {
		case g := <-seen:
			got[g] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("sample seen through %v only", got)
		}
	}
	if v := nodeValue(t, nc, "v", "temp"); v != 1 {
		t.Errorf("reading the node returns %v, want 1", v)
	}

	p := data.NewPointFloat("temp", "", 2)
	p.Time = time.Now()
	p.Origin = "user"
	if err := client.SendNodePoint(nc, "v", p, true); err != nil {
		t.Fatal(err)
	}
	if s := storedPoints(t, nc, root.ID, root.ID, "v", "temp"); len(s) != 1 || s[0] != 2 {
		t.Errorf("stored %v, want only the user's 2", s)
	}
}

// The average of the samples so far is written before the NATS server stops.
func TestRecordShutdown(t *testing.T) {
	opts := server.TestServerOptions
	nc, root, stop, err := server.TestServerOpts(opts)
	if err != nil {
		t.Fatal(err)
	}
	sendScopeNode(t, nc, client.Variable{ID: "v", Parent: root.ID, Description: "v"})
	setPolicy(t, nc, "v", "", "period")
	for i := 1; i <= 3; i++ {
		sendSample(t, nc, "v", "temp", float64(i))
	}
	if s := storedPoints(t, nc, root.ID, root.ID, "v", "temp"); len(s) != 1 {
		t.Errorf("stored %v before the stop, want one", s)
	}
	stop()

	nc, root, stop, err = server.TestServerOptsKeepStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s := storedPoints(t, nc, root.ID, root.ID, "v", "temp")
	if len(s) != 2 || s[1] != 2.5 {
		t.Errorf("stored %v after the restart, want 1 and 2.5", s)
	}
	if v := nodeValue(t, nc, "v", "temp"); v != 2.5 {
		t.Errorf("value %v after the restart, want 2.5", v)
	}
}

// A link's copies follow the policy of the destination.
func TestRecordPointLink(t *testing.T) {
	r := newLinkRig(t)
	r.variable("src", r.root.ID)
	r.variable("dst", r.root.ID)
	copies := r.watch("dst", "link")
	sendScopeNode(t, r.nc, client.PointLink{ID: "link", Parent: r.root.ID,
		NodeID: "src", PointType: "temp", DestNodeID: "dst"})
	r.waitCopying(copies, "src", "temp", "cpu")

	stored := func(id string) int {
		return len(storedPoints(t, r.nc, r.root.ID, r.root.ID, id, "temp"))
	}
	if stored("dst") == 0 {
		t.Error("the first copy should be stored without a policy")
	}

	setPolicy(t, r.nc, "dst", "temp", "none")
	src, dst := stored("src"), stored("dst")
	r.send("src", "temp", "cpu", 7)
	r.expect(copies, "temp", "cpu", 7)
	if n := stored("dst"); n != dst {
		t.Error("a copy was stored with policy none")
	}
	if n := stored("src"); n != src+1 {
		t.Error("the source point should be stored")
	}
}

// The store turns field mode off when its time has passed, also on a node with
// no samples, and says so to other clients.
func TestRecordFieldModeEnds(t *testing.T) {
	r := newLinkRig(t)
	r.variable("v", r.root.ID)
	off := make(chan float64, 10)
	sub, err := r.nc.Subscribe("up."+r.root.ID+".v."+data.PointTypeFieldMode+".*", func(msg *nats.Msg) {
		if pts, err := data.DecodePoints(msg.Data); err == nil && len(pts) > 0 {
			off <- pts[0].Val()
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	p := data.NewPointFloat(data.PointTypeFieldMode, "", 1)
	p.Time = time.Now().Add(-15*time.Minute + 2*time.Second)
	p.Origin = "test"
	if err := client.SendNodePoint(r.nc, "v", p, true); err != nil {
		t.Fatal(err)
	}
	for _, want := range []float64{1, 0} {
		select {
		case got := <-off:
			if got != want {
				t.Fatalf("field mode %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("timeout waiting for field mode %v", want)
		}
	}
	if v := nodeValue(t, r.nc, "v", data.PointTypeFieldMode); v != 0 {
		t.Errorf("field mode is %v", v)
	}
}

// A policy decides what an instance syncs, and never limits what an upstream
// writes for a device.
func TestRecordSync(t *testing.T) {
	ncU, rootU, stopU, err := server.TestServer("2")
	if err != nil {
		t.Fatal(err)
	}
	defer stopU()
	ncD, rootD, stopD, err := server.TestServer()
	if err != nil {
		t.Fatal(err)
	}
	defer stopD()

	sendScopeNode(t, ncD, client.Variable{ID: "v", Parent: rootD.ID, Description: "v"})
	setPolicy(t, ncD, "v", "raw", "none")
	setPolicy(t, ncU, rootU.ID, "", "none")
	sendScopeNode(t, ncD, client.Sync{ID: "sync-id", Parent: rootD.ID,
		Description: "up", URI: server.TestServerOptions2.NatsServer})
	waitFor(t, 10*time.Second, "node to sync", func() bool {
		nodes, err := client.GetNodes(ncU, "all", "v", "", false)
		return err == nil && len(nodes) > 0
	})

	sendSample(t, ncD, "v", "raw", 1)
	sendSample(t, ncD, "v", "temp", 2)
	waitFor(t, 10*time.Second, "sample to sync", func() bool {
		return nodeValue(t, ncU, "v", "temp") == 2
	})
	if s := storedPoints(t, ncU, rootD.ID, rootD.ID, "v", "raw"); len(s) != 0 {
		t.Errorf("a point that is not stored was synced: %v", s)
	}

	for typ, v := range map[string]float64{"raw": 5, "setpoint": 6} {
		p := data.NewPointFloat(typ, "", v)
		p.Time = time.Now()
		p.Origin = "test"
		if err := client.SendNodePointsPolicy(ncU, "v", "none", data.Points{p}, true); err != nil {
			t.Fatal(err)
		}
		waitFor(t, 10*time.Second, typ+" to reach the device", func() bool {
			return nodeValue(t, ncD, "v", typ) == v
		})
	}

	// field mode turned on from the upstream stores every point on the
	// device, which then sync
	p := data.NewPointFloat(data.PointTypeFieldMode, "", 1)
	p.Time = time.Now()
	p.Origin = "test"
	if err := client.SendNodePoint(ncU, "v", p, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "field mode to reach the device", func() bool {
		return nodeValue(t, ncD, "v", data.PointTypeFieldMode) == 1
	})
	sendSample(t, ncD, "v", "raw", 7)
	waitFor(t, 10*time.Second, "sample to sync in field mode", func() bool {
		return nodeValue(t, ncU, "v", "raw") == 7
	})
}
