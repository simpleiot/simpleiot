package server

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/store"
)

// TestTrimStore runs what siot store trim runs against a store on disk:
// it refuses while the store is in use, a dry run changes nothing, and a
// run removes the old history and keeps the current values.
func TestTrimStore(t *testing.T) {
	dir := t.TempDir()

	open := func() (*natsserver.Server, *nats.Conn, jetstream.JetStream) {
		t.Helper()
		ns, err := natsserver.NewServer(&natsserver.Options{
			DontListen: true,
			NoSigs:     true,
			JetStream:  true,
			StoreDir:   dir,
		})
		if err != nil {
			t.Fatal(err)
		}
		ns.Start()
		if !ns.ReadyForConnections(10 * time.Second) {
			t.Fatal("NATS server did not start")
		}
		nc, err := nats.Connect("", nats.InProcessServer(ns))
		if err != nil {
			t.Fatal(err)
		}
		js, err := jetstream.New(nc)
		if err != nil {
			t.Fatal(err)
		}
		return ns, nc, js
	}
	shut := func(ns *natsserver.Server, nc *nats.Conn) {
		nc.Close()
		ns.Shutdown()
		ns.WaitForShutdown()
	}

	ctx := context.Background()

	// the store creates the root's history stream and its state stream
	ns, nc, js := open()
	if _, err := store.NewJetStreamDb(nc, "", store.JsConfig{}); err != nil {
		t.Fatal(err)
	}
	var history string
	names := js.StreamNames(ctx, jetstream.WithStreamListSubject("inst.>"))
	for n := range names.Name() {
		history = n
	}
	if history == "" {
		t.Fatal("the store created no history stream:", names.Err())
	}
	prefix := strings.ReplaceAll(history, "_", ".") + ".N1.p."
	desc := prefix + "description.0"
	if _, err := js.Publish(ctx, desc, []byte("pump house")); err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if _, err := js.Publish(ctx, prefix+"value.0", []byte{byte(i)}); err != nil {
			t.Fatal(err)
		}
	}
	// NATS copies into the state stream on its own time
	stateName := strings.Replace(history, "inst_", "state_", 1)
	state, err := js.Stream(ctx, stateName)
	if err != nil {
		t.Fatal(err)
	}
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		msg, err := state.GetLastMsgForSubject(ctx, client.StateSubject(prefix+"value.0"))
		if err == nil && msg.Data[0] == 39 {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("the state stream never held the newest value:", err)
		}
	}
	shut(ns, nc)

	time.Sleep(1500 * time.Millisecond)

	var out bytes.Buffer
	trim := func(dry bool) error {
		out.Reset()
		return TrimStore(StoreTrimOptions{
			DataDir: dir, OlderThan: time.Second, DryRun: dry, Out: &out})
	}

	// in use
	unlock, err := lockStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := trim(false); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("trim of a store in use: %v, want it refused", err)
	}
	unlock()

	if err := trim(true); err != nil {
		t.Fatal("dry run:", err)
	}
	if !strings.Contains(out.String(), "are older than 1s") {
		t.Fatalf("dry run reported:\n%v", out.String())
	}
	if strings.Contains(out.String(), "after:") {
		t.Fatalf("a dry run reported a result:\n%v", out.String())
	}

	if err := trim(false); err != nil {
		t.Fatal("trim:", err)
	}
	if !strings.Contains(out.String(), "0 messages kept") ||
		!strings.Contains(out.String(), "after:") {
		t.Fatalf("trim reported:\n%v", out.String())
	}

	// no store
	err = TrimStore(StoreTrimOptions{
		DataDir: t.TempDir(), OlderThan: time.Hour, Out: &out})
	if err == nil {
		t.Fatal("trim of a directory without a store was accepted")
	}

	// the history is gone and the current values are still there
	ns, nc, js = open()
	defer shut(ns, nc)
	h, err := js.Stream(ctx, history)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.GetLastMsgForSubject(ctx, desc); err == nil {
		t.Fatal("the description is still in the history")
	}
	state, err = js.Stream(ctx, stateName)
	if err != nil {
		t.Fatal(err)
	}
	msg, err := state.GetLastMsgForSubject(ctx, client.StateSubject(desc))
	if err != nil || string(msg.Data) != "pump house" {
		t.Fatalf("the description in the state stream: %v, error %v", msg, err)
	}
}
