package client

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// newPumpServer starts a JetStream server for pump tests and returns a
// JetStream context on a full-access connection. users, when set, are the
// server's only accounts.
func newPumpServer(t *testing.T, users []*server.User) (*server.Server, jetstream.JetStream) {
	t.Helper()

	dir, err := os.MkdirTemp("", "siot-pump-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	ns, err := server.NewServer(&server.Options{
		Port:      -1,
		JetStream: true,
		StoreDir:  dir,
		NoSigs:    true,
		Users:     users,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("NATS server failed to start")
	}
	t.Cleanup(ns.Shutdown)

	var opts []nats.Option
	if len(users) > 0 {
		opts = append(opts, nats.UserInfo(users[0].Username, users[0].Password))
	}
	nc, err := nats.Connect(ns.ClientURL(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return ns, js
}

func pumpWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	start := time.Now()
	for !cond() {
		if time.Since(start) > 15*time.Second {
			t.Fatal("timeout waiting for", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func streamMsgs(t *testing.T, js jetstream.JetStream, name string) uint64 {
	t.Helper()
	s, err := js.Stream(context.Background(), name)
	if err != nil {
		return 0
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.State.Msgs
}

// streamValues returns the payloads stored in a stream, oldest first.
func streamValues(t *testing.T, js jetstream.JetStream, name string) []string {
	t.Helper()
	ctx := context.Background()
	s, err := js.Stream(ctx, name)
	if err != nil {
		return nil
	}
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for seq := info.State.FirstSeq; seq <= info.State.LastSeq && seq > 0; seq++ {
		m, err := s.GetMsg(ctx, seq)
		if err != nil {
			continue
		}
		out = append(out, string(m.Data))
	}
	return out
}

func slowPump(t *testing.T, delay time.Duration) {
	t.Helper()
	pumpWindowDelay = delay
	stateInactive = time.Second
	t.Cleanup(func() {
		pumpWindowDelay = 0
		stateInactive = 30 * time.Second
	})
}

const (
	pumpTestName  = "inst_b_o"
	pumpTestState = "state_b_o"
	pumpTestRPM   = "inst.b.o.n1.p.rpm.0"
	pumpTestTemp  = "inst.b.o.n1.p.temp.0"
	pumpTestMode  = "inst.b.o.n1.p.mode.0"
)

// newPumpSource starts a server with a history stream and its state stream,
// set up the way the store does.
func newPumpSource(t *testing.T) jetstream.JetStream {
	t.Helper()
	ctx := context.Background()
	_, js := newPumpServer(t, nil)
	_, err := js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     pumpTestName,
		Subjects: []string{"inst.b.o.>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     pumpTestState,
		Subjects: []string{"state.b.o.>"},
		Sources: []*jetstream.StreamSource{{
			Name: pumpTestName,
			SubjectTransforms: []jetstream.SubjectTransformConfig{{
				Source:      "inst.b.o.>",
				Destination: "state.b.o.>",
			}},
		}},
		MaxMsgsPerSubject: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func pumpPublish(t *testing.T, js jetstream.JetStream, subject, payload string) uint64 {
	t.Helper()
	ack, err := js.Publish(context.Background(), subject, []byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return ack.Sequence
}

// stateValue returns what the state stream holds for a storage subject.
func stateValue(t *testing.T, js jetstream.JetStream, subject string) string {
	t.Helper()
	ctx := context.Background()
	s, err := js.Stream(ctx, pumpTestState)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.GetLastMsgForSubject(ctx, StateSubject(subject))
	if err != nil {
		return ""
	}
	return string(m.Data)
}

// ackFirst acknowledges the first n messages of the source for the
// receiving instance "up", as an earlier session would have.
func ackFirst(t *testing.T, src jetstream.JetStream, n int) {
	t.Helper()
	ctx := context.Background()
	c, err := src.CreateOrUpdateConsumer(ctx, pumpTestName, jetstream.ConsumerConfig{
		Durable:   "sync-up",
		AckPolicy: jetstream.AckExplicitPolicy,
	})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := c.Fetch(n)
	if err != nil {
		t.Fatal(err)
	}
	for m := range batch.Messages() {
		if err := m.DoubleAck(ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func startPump(t *testing.T, src, dst jetstream.JetStream) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	p, err := runPump(ctx, src, dst, "test", "b", "o", "up")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
}

// TestPumpState covers a reconnect after time offline: the current value of
// each subject that changed is stored on the receiving side ahead of the
// backlog, a subject that did not change is not sent again, and once the
// history has caught up it alone carries new points.
func TestPumpState(t *testing.T) {
	slowPump(t, 400*time.Millisecond)
	ctx := context.Background()

	src := newPumpSource(t)
	_, dst := newPumpServer(t, nil)

	// an earlier session sent rpm and the first temps
	pumpPublish(t, src, pumpTestRPM, "rpm-1")
	pumpPublish(t, src, pumpTestTemp, "temp-0")
	pumpPublish(t, src, pumpTestTemp, "temp-1")
	ackFirst(t, src, 3)

	// the state stream stores a copy later than the history stores the
	// message; keep the two sessions apart as a real outage does
	pumpWait(t, "state stream", func() bool {
		return stateValue(t, src, pumpTestTemp) == "temp-1"
	})
	time.Sleep(50 * time.Millisecond)

	// the backlog written while offline
	const backlog = 1000
	for i := 2; i <= backlog; i++ {
		pumpPublish(t, src, pumpTestTemp, fmt.Sprintf("temp-%v", i))
	}
	last := pumpPublish(t, src, pumpTestMode, "mode-1")
	newest := fmt.Sprintf("temp-%v", backlog)
	pumpWait(t, "state stream", func() bool {
		return stateValue(t, src, pumpTestTemp) == newest &&
			stateValue(t, src, pumpTestMode) == "mode-1"
	})

	startPump(t, src, dst)

	pumpWait(t, "current values", func() bool {
		return streamMsgs(t, dst, pumpTestName) >= 2
	})
	got := streamValues(t, dst, pumpTestName)
	if len(got) >= int(last)-3 {
		t.Fatalf("history already caught up (%v messages); the test proves nothing", len(got))
	}
	if got[0] != newest || got[1] != "mode-1" {
		t.Errorf("first stored are %q, expected the current temp and mode", got[:2])
	}
	if got[2] != "temp-2" {
		t.Errorf("history starts with %q, expected temp-2", got[2])
	}

	// two current values, then the 999 temps and the mode of the backlog
	pumpWait(t, "history to catch up", func() bool {
		return streamMsgs(t, dst, pumpTestName) == last-1
	})
	got = streamValues(t, dst, pumpTestName)
	if got[len(got)-1] != "mode-1" || got[len(got)-2] != newest {
		t.Errorf("last stored are %q, expected the history's newest", got[len(got)-2:])
	}

	// the consumer that read the state stream expires
	s, err := src.Stream(ctx, pumpTestState)
	if err != nil {
		t.Fatal(err)
	}
	pumpWait(t, "state consumer to go away", func() bool {
		n := 0
		for range s.ConsumerNames(ctx).Name() {
			n++
		}
		return n == 0
	})

	// once caught up, the history alone carries new points
	pumpPublish(t, src, pumpTestTemp, "temp-after")
	pumpWait(t, "point after catch-up", func() bool {
		return streamMsgs(t, dst, pumpTestName) == last
	})
	time.Sleep(200 * time.Millisecond)
	if n := streamMsgs(t, dst, pumpTestName); n != last {
		t.Errorf("%v messages stored after catch-up, expected %v", n, last)
	}
}

// TestPumpStateFirstSync checks that a first sync, with no durable consumer
// yet, sends every subject's current value ahead of the history.
func TestPumpStateFirstSync(t *testing.T) {
	slowPump(t, 200*time.Millisecond)

	src := newPumpSource(t)
	_, dst := newPumpServer(t, nil)

	pumpPublish(t, src, pumpTestRPM, "rpm-1")
	pumpPublish(t, src, pumpTestMode, "mode-1")
	for i := 1; i <= 600; i++ {
		pumpPublish(t, src, pumpTestTemp, fmt.Sprintf("temp-%v", i))
	}
	pumpWait(t, "state stream", func() bool {
		return stateValue(t, src, pumpTestTemp) == "temp-600"
	})

	startPump(t, src, dst)

	pumpWait(t, "current values", func() bool {
		return streamMsgs(t, dst, pumpTestName) >= 3
	})
	got := streamValues(t, dst, pumpTestName)
	if len(got) >= 602 {
		t.Fatalf("history already caught up (%v messages); the test proves nothing", len(got))
	}
	if got[0] != "rpm-1" || got[1] != "mode-1" || got[2] != "temp-600" {
		t.Errorf("first stored are %q, expected every current value", got[:3])
	}

	pumpWait(t, "history to catch up", func() bool {
		return streamMsgs(t, dst, pumpTestName) == 3+602
	})
}

// TestPumpStateExpired covers a peer that was offline longer than the
// history is kept: a subject whose only message aged out still reaches the
// receiving side, from the state stream.
func TestPumpStateExpired(t *testing.T) {
	slowPump(t, 0)
	ctx := context.Background()

	src := newPumpSource(t)
	_, dst := newPumpServer(t, nil)

	pumpPublish(t, src, pumpTestRPM, "rpm-1")
	ackFirst(t, src, 1)

	// written while offline, and aged out before the peer returns
	idle := pumpPublish(t, src, pumpTestMode, "mode-1")
	for i := 1; i <= 300; i++ {
		pumpPublish(t, src, pumpTestTemp, fmt.Sprintf("temp-%v", i))
	}
	pumpWait(t, "state stream", func() bool {
		return stateValue(t, src, pumpTestTemp) == "temp-300"
	})

	s, err := src.Stream(ctx, pumpTestName)
	if err != nil {
		t.Fatal(err)
	}
	// what age expiry does: remove the oldest messages
	if err := s.Purge(ctx, jetstream.WithPurgeSequence(idle+100)); err != nil {
		t.Fatal(err)
	}

	startPump(t, src, dst)

	// every current value, then the 201 temps left in the history
	pumpWait(t, "history to catch up", func() bool {
		return streamMsgs(t, dst, pumpTestName) == 3+201
	})
	got := streamValues(t, dst, pumpTestName)
	found := false
	for _, v := range got {
		if v == "mode-1" {
			found = true
		}
	}
	if !found {
		t.Error("the value whose history aged out did not reach the receiving side")
	}
	if got[len(got)-1] != "temp-300" {
		t.Errorf("last stored is %q, expected temp-300", got[len(got)-1])
	}
}

// TestPumpStateSmallBacklog checks that a backlog that fits in one window
// is sent as it is, with nothing ahead of it.
func TestPumpStateSmallBacklog(t *testing.T) {
	slowPump(t, 0)

	src := newPumpSource(t)
	_, dst := newPumpServer(t, nil)

	// two messages, so the backlog starts after the oldest in the history
	pumpPublish(t, src, pumpTestRPM, "rpm-0")
	pumpPublish(t, src, pumpTestRPM, "rpm-1")
	ackFirst(t, src, 2)
	for i := 1; i <= 10; i++ {
		pumpPublish(t, src, pumpTestTemp, fmt.Sprintf("temp-%v", i))
	}

	startPump(t, src, dst)

	pumpWait(t, "history to catch up", func() bool {
		return streamMsgs(t, dst, pumpTestName) >= 10
	})
	time.Sleep(200 * time.Millisecond)
	if got := streamValues(t, dst, pumpTestName); len(got) != 10 || got[0] != "temp-1" {
		t.Errorf("stored %v messages starting with %q, expected the 10 of the backlog",
			len(got), got[0])
	}
}

// TestPumpStateMissing covers a source without a state stream, an instance
// from before them: the history still catches up.
func TestPumpStateMissing(t *testing.T) {
	slowPump(t, 0)
	ctx := context.Background()

	_, src := newPumpServer(t, nil)
	_, err := src.CreateStream(ctx, jetstream.StreamConfig{
		Name:     pumpTestName,
		Subjects: []string{"inst.b.o.>"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, dst := newPumpServer(t, nil)

	for i := 1; i <= 600; i++ {
		pumpPublish(t, src, pumpTestTemp, fmt.Sprintf("temp-%v", i))
	}

	startPump(t, src, dst)

	pumpWait(t, "history to catch up", func() bool {
		return streamMsgs(t, dst, pumpTestName) == 600
	})
}
