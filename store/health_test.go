package store

import (
	"context"
	"testing"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/data"
)

func TestProbeSubject(t *testing.T) {
	cases := map[string]string{
		"inst.b.o.node.p.value.0": "inst.b.o.health",
		"inst.b.o.parent.ep.kid":  "inst.b.o.health",
		"other.subject":           "",
		"inst.b":                  "",
	}
	for in, want := range cases {
		if got := probeSubject(in); got != want {
			t.Errorf("probeSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteHealthIgnoresNoStream(t *testing.T) {
	var h writeHealth
	h.record("inst.b.o.n.p.t.0", jetstream.ErrNoStreamResponse)
	if h.err != nil {
		t.Fatal("a publish with no stream should not count as a store failure")
	}
}

// TestWriteHealth fills the root stream so writes fail, then checks that
// the failure is reported and that it clears once the stream accepts writes
// again.
func TestWriteHealth(t *testing.T) {
	db, cleanup := newTestJsDb(t)
	defer cleanup()

	rootID := db.rootNodeID()
	if err := db.writeHealth(); err != nil {
		t.Fatal("healthy store reported:", err)
	}

	ctx := context.Background()
	stream, err := db.js.Stream(ctx, streamName(rootID, rootID))
	if err != nil {
		t.Fatal(err)
	}
	info, err := stream.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// refuse every new message, as a stream that cannot write does
	cfg := info.Config
	cfg.MaxMsgs = int64(info.State.Msgs)
	cfg.Discard = jetstream.DiscardNew
	if _, err := db.js.UpdateStream(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	err = db.nodePoints(rootID, data.Points{
		data.NewPointString(data.PointTypeDescription, "", "full")})
	if err == nil {
		t.Fatal("write to a full stream succeeded")
	}

	if err := db.writeHealth(); err == nil {
		t.Fatal("store with a failing stream reported healthy")
	}

	cfg.MaxMsgs = -1
	cfg.Discard = jetstream.DiscardOld
	if _, err := db.js.UpdateStream(ctx, cfg); err != nil {
		t.Fatal(err)
	}

	if err := db.writeHealth(); err != nil {
		t.Fatal("recovered store reported:", err)
	}
	if err := db.writeHealth(); err != nil {
		t.Fatal("cleared store reported:", err)
	}

	// loading the stream again skips the probe message, and the refused
	// write is not there
	db2, err := NewJetStreamDb(db.nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := db2.cachedNodePoints(rootID).Find(data.PointTypeDescription, ""); ok &&
		p.Txt() == "full" {
		t.Fatal("refused write was stored")
	}
}
