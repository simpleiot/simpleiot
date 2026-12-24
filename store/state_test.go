package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

func stateWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	start := time.Now()
	for !cond() {
		if time.Since(start) > 10*time.Second {
			t.Fatal("timeout waiting for", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// stateText returns the text of the point a state stream holds for a storage
// subject, "" if it holds none.
func stateText(t *testing.T, db *DbJetStream, name, storageSubject string) string {
	t.Helper()
	ctx := context.Background()
	s, err := db.js.Stream(ctx, name)
	if err != nil {
		return ""
	}
	msg, err := s.GetLastMsgForSubject(ctx, client.StateSubject(storageSubject))
	if err != nil {
		return ""
	}
	pts, err := data.DecodePoints(msg.Data)
	if err != nil || len(pts) == 0 {
		t.Fatalf("state stream holds no points for %v: %v", storageSubject, err)
	}
	return pts[0].Txt()
}

func textPayload(typ, text string) []byte {
	pts := data.Points{data.NewPointString(typ, "", text)}
	return pts.Encode()
}

// TestStateStreamSeed covers the first start after an upgrade: a history
// stream that already holds messages gets a state stream with the newest
// message of each subject, without NATS replaying the history, and messages
// written afterward are copied by NATS.
func TestStateStreamSeed(t *testing.T) {
	db, cleanup := newTestJsDb(t)
	defer cleanup()
	ctx := context.Background()

	b, o := "B1", "O1"
	history, err := db.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     streamName(b, o),
		Subjects: []string{streamCaptureSubject(b, o)},
	})
	if err != nil {
		t.Fatal(err)
	}

	busy := nodePointSubject(b, o, "N1", data.PointTypeDescription, "")
	idle := nodePointSubject(b, o, "N2", data.PointTypeDescription, "")
	if _, err := db.js.Publish(ctx, idle, textPayload(data.PointTypeDescription, "idle")); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 50; i++ {
		_, err := db.js.Publish(ctx, busy, textPayload(data.PointTypeDescription, fmt.Sprintf("v%v", i)))
		if err != nil {
			t.Fatal(err)
		}
	}

	state, err := db.ensureStateStream(ctx, history)
	if err != nil {
		t.Fatal("ensureStateStream:", err)
	}
	name := client.StateStreamName(b, o)

	info, err := state.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.State.Msgs != 2 {
		t.Errorf("state stream holds %v messages, expected one per subject", info.State.Msgs)
	}
	if info.Config.Metadata[stateSeededKey] == "" {
		t.Error("state stream is not marked as seeded")
	}
	if got := stateText(t, db, name, busy); got != "v50" {
		t.Errorf("busy subject is %q in the state stream, expected v50", got)
	}
	if got := stateText(t, db, name, idle); got != "idle" {
		t.Errorf("idle subject is %q in the state stream, expected idle", got)
	}

	// the state stream covers the history up to here
	seen := 0
	_, next, err := db.readState(ctx, state, func(string, []byte) { seen++ })
	if err != nil {
		t.Fatal("readState:", err)
	}
	if seen != 2 || next != 52 {
		t.Errorf("read %v messages and continue at %v, expected 2 and 52", seen, next)
	}

	// NATS copies what is written from here on
	if _, err := db.js.Publish(ctx, busy, textPayload(data.PointTypeDescription, "v51")); err != nil {
		t.Fatal(err)
	}
	stateWait(t, "the new message in the state stream", func() bool {
		return stateText(t, db, name, busy) == "v51"
	})
	_, next, err = db.readState(ctx, state, func(string, []byte) {})
	if err != nil {
		t.Fatal("readState:", err)
	}
	if next != 53 {
		t.Errorf("continue at %v after one copied message, expected 53", next)
	}

	// seeding again changes nothing: a subject keeps its newer message
	if err := db.seedStateStream(ctx, history, state); err != nil {
		t.Fatal("seeding again:", err)
	}
	if got := stateText(t, db, name, busy); got != "v51" {
		t.Errorf("busy subject is %q after seeding again, expected v51", got)
	}
}

// TestReadHistoryTail checks the read of the history a state stream does not
// hold yet.
func TestReadHistoryTail(t *testing.T) {
	db, cleanup := newTestJsDb(t)
	defer cleanup()
	ctx := context.Background()

	history, err := db.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     streamName("B1", "O1"),
		Subjects: []string{streamCaptureSubject("B1", "O1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	subject := nodePointSubject("B1", "O1", "N1", data.PointTypeDescription, "")
	for i := 1; i <= 5; i++ {
		_, err := db.js.Publish(ctx, subject, textPayload(data.PointTypeDescription, fmt.Sprintf("v%v", i)))
		if err != nil {
			t.Fatal(err)
		}
	}

	var got []string
	read := func(_ string, payload []byte) {
		pts, _ := data.DecodePoints(payload)
		got = append(got, pts[0].Txt())
	}

	next, err := db.readHistoryTail(ctx, history, 4, read)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[v4 v5]" || next != 6 {
		t.Errorf("read %v and continue at %v, expected [v4 v5] and 6", got, next)
	}

	got = nil
	next, err = db.readHistoryTail(ctx, history, 6, read)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 || next != 6 {
		t.Errorf("read %v and continue at %v, expected nothing and 6", got, next)
	}
}

// TestStateStreamKeepsCurrentValues checks what the state stream is for:
// current values survive the removal of all history, as age expiry does to a
// value that has not changed for longer than history is kept. They load at
// the next start, and an edge written afterward keeps the points it had.
func TestStateStreamKeepsCurrentValues(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "siot-js-test-*")
	if err != nil {
		t.Fatal("Error creating temp dir:", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	ns, nc := newTestNatsServer(t, tmpDir)

	db, err := NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal("Error creating JetStream db:", err)
	}
	rootID := db.rootNodeID()
	ctx := context.Background()

	groupID := uuid.New().String()
	mkTestNode(t, db, rootID, groupID, data.NodeTypeGroup, "pump house")

	name := streamName(rootID, rootID)
	subject := nodePointSubject(rootID, rootID, groupID, data.PointTypeDescription, "")
	stateWait(t, "the description in the state stream", func() bool {
		return stateText(t, db, client.StateStreamName(rootID, rootID), subject) == "pump house"
	})

	history, err := db.js.Stream(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := history.Purge(ctx); err != nil {
		t.Fatal("Error removing history:", err)
	}

	nc.Close()
	ns.Shutdown()
	ns.WaitForShutdown()

	ns, nc = newTestNatsServer(t, tmpDir)
	defer func() {
		nc.Close()
		ns.Shutdown()
	}()

	db, err = NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal("Error reopening JetStream db:", err)
	}

	nodes, err := db.getNodes(nil, rootID, groupID, "", false)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("group after restart: %v nodes, error %v", len(nodes), err)
	}
	if nodes[0].Type != data.NodeTypeGroup || nodes[0].Desc() != "pump house" {
		t.Errorf("group after restart is %v %q, expected a group named pump house",
			nodes[0].Type, nodes[0].Desc())
	}

	// an edge point written now merges with the stored edge, which is in
	// the state stream only
	err = db.edgePoints(groupID, rootID, data.Points{
		data.NewPointFloat(data.PointTypeTombstone, "", 1),
	})
	if err != nil {
		t.Fatal("Error deleting group:", err)
	}
	e, ok := db.edgeCache.Get(rootID, groupID)
	if !ok || e.Type != data.NodeTypeGroup || !e.IsTombstone() {
		t.Errorf("edge after delete is %+v, expected a deleted group", e)
	}
	history, err = db.js.Stream(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := db.lastOwnMsg(ctx, history, edgePointSubject(rootID, rootID, rootID, groupID))
	if err != nil || msg == nil {
		t.Fatal("stored edge:", err)
	}
	pts, _ := data.DecodePoints(msg.Data)
	types := map[string]bool{}
	for _, p := range pts {
		types[p.Type] = true
	}
	if !types[data.PointTypeNodeType] || !types[data.PointTypeTombstone] {
		t.Errorf("stored edge holds %v, expected the node type and the tombstone", pts)
	}
}

// TestStateStreamPurge checks that a node's subjects leave both streams
// when they are purged. NATS copies messages to a state stream, not purges.
func TestStateStreamPurge(t *testing.T) {
	db, cleanup := newTestJsDb(t)
	defer cleanup()

	rootID := db.rootNodeID()
	groupID := uuid.New().String()
	keepID := uuid.New().String()
	mkTestNode(t, db, rootID, groupID, data.NodeTypeGroup, "going")
	mkTestNode(t, db, rootID, keepID, data.NodeTypeGroup, "staying")

	state := client.StateStreamName(rootID, rootID)
	going := nodePointSubject(rootID, rootID, groupID, data.PointTypeDescription, "")
	staying := nodePointSubject(rootID, rootID, keepID, data.PointTypeDescription, "")
	stateWait(t, "the descriptions in the state stream", func() bool {
		return stateText(t, db, state, going) == "going" &&
			stateText(t, db, state, staying) == "staying"
	})

	if err := db.purgeNodeSubjects(groupID, []string{rootID}); err != nil {
		t.Fatal("purgeNodeSubjects:", err)
	}

	filter := fmt.Sprintf("inst.%v.%v.%v.>", rootID, rootID, groupID)
	if n := streamSubjectCount(t, db, streamName(rootID, rootID), filter); n != 0 {
		t.Errorf("%v subjects of the node left in the history stream", n)
	}
	if n := streamSubjectCount(t, db, state, client.StateSubject(filter)); n != 0 {
		t.Errorf("%v subjects of the node left in the state stream", n)
	}
	if got := stateText(t, db, state, staying); got != "staying" {
		t.Errorf("the other node is %q in the state stream, expected staying", got)
	}
}
