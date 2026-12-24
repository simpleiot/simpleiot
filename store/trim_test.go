package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

// reportToStore writes the storeAge point straight to the store, as the
// store's point handler does for client.SendNodePoint.
func reportToStore(db *DbJetStream) func(time.Duration) error {
	return func(age time.Duration) error {
		return db.nodePoints(db.rootNodeID(), data.Points{
			data.NewPointFloat(data.PointTypeStoreAge, "", age.Seconds())})
	}
}

func streamConfig(t *testing.T, db *DbJetStream, name string) jetstream.StreamConfig {
	t.Helper()
	s, err := db.js.Stream(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.Config
}

func streamFirstTime(t *testing.T, db *DbJetStream, name string) time.Time {
	t.Helper()
	s, err := db.js.Stream(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.State.FirstTime
}

func storeAgePoint(db *DbJetStream) time.Duration {
	pts := db.cachedNodePoints(db.meta.RootID)
	v, _ := pts.Value(data.PointTypeStoreAge, "")
	return time.Duration(v * float64(time.Second))
}

// TestTrimSteps runs the trimmer against a disk that stays nearly full,
// with a clock the test sets. Each pass shortens the age by 5% of the age
// in effect, the trimmer waits while NATS is still removing messages, it
// stops at the floor and reports it, and it never raises the age.
func TestTrimSteps(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxAge: 200 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	name := streamName(rootID, rootID)

	free := uint64(50)
	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return free, 100, nil
	}, reportToStore(db))
	oldest := streamFirstTime(t, db, name)
	age := 100 * time.Hour
	tr.now = func() time.Time { return oldest.Add(age) }

	// with room on the disk nothing changes
	tr.pass(ctx)
	if got := db.historyAge(); got != 200*time.Hour {
		t.Fatalf("age %v with room on the disk, want the configured 200h", got)
	}
	if got := storeAgePoint(db); got != 200*time.Hour {
		t.Fatalf("storeAge point is %v, want the configured 200h", got)
	}

	// short of space: the oldest message is 100 hours old, so that is the
	// age in effect, and the step is 5% of it
	free = 5
	tr.pass(ctx)
	if got := db.historyAge(); got != 95*time.Hour {
		t.Fatalf("age %v after the first step, want 95h", got)
	}
	if got := streamConfig(t, db, name).MaxAge; got != 95*time.Hour {
		t.Fatalf("stream keeps %v, want 95h", got)
	}
	if got := storeAgePoint(db); got != 95*time.Hour {
		t.Fatalf("storeAge point is %v, want 95h", got)
	}

	// the oldest message is still older than the limit: NATS has not
	// finished, so the trimmer waits
	tr.pass(ctx)
	if got := db.historyAge(); got != 95*time.Hour {
		t.Fatalf("age %v while NATS is still removing messages, want 95h", got)
	}

	// once the oldest message is inside the limit, the next step follows
	for _, c := range []struct{ oldest, want time.Duration }{
		{95 * time.Hour, 90*time.Hour + 15*time.Minute},
		{80 * time.Hour, 76 * time.Hour},
		{61 * time.Minute, time.Hour},
	} {
		age = c.oldest
		tr.pass(ctx)
		if got := db.historyAge(); got != c.want {
			t.Fatalf("age %v with the oldest message at %v, want %v", got, c.oldest, c.want)
		}
		if err := tr.health(); err != nil {
			t.Fatalf("reported %v before the floor", err)
		}
	}

	// at the floor it stops and reports
	age = time.Hour
	tr.pass(ctx)
	if tr.health() == nil {
		t.Fatal("no report at the floor")
	}
	if got := db.historyAge(); got != time.Hour {
		t.Fatalf("age %v at the floor, want 1h", got)
	}

	// between the thresholds nothing changes
	free = 12
	tr.pass(ctx)
	if tr.health() == nil {
		t.Fatal("report cleared before space was freed")
	}

	free = 20
	tr.pass(ctx)
	if err := tr.health(); err != nil {
		t.Fatal("report not cleared:", err)
	}
	if got := db.historyAge(); got != time.Hour {
		t.Fatal("age raised by the trimmer:", got)
	}
}

// TestTrimStoreNotTheCause checks that the trimmer leaves the history alone
// when the disk is short of more space than the store holds: something else
// fills the disk, and removing history would not make room.
func TestTrimStoreNotTheCause(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxAge: 200 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()

	// 5 free of 100, so 10 more are needed to clear the pressure
	onDisk := uint64(9)
	tr := newTrimmer(db, func() (uint64, uint64, error) {
		return 4 * onDisk, onDisk, nil
	}, func() (uint64, uint64, error) {
		return 5, 100, nil
	}, reportToStore(db))
	oldest := streamFirstTime(t, db, streamName(rootID, rootID))
	tr.now = func() time.Time { return oldest.Add(100 * time.Hour) }

	tr.pass(ctx)
	if got := db.historyAge(); got != 200*time.Hour {
		t.Fatalf("age %v with a store smaller than the shortfall, want 200h", got)
	}
	if tr.health() == nil {
		t.Fatal("no report of a disk the store cannot relieve")
	}

	// a store that holds enough is trimmed
	onDisk = 10
	tr.pass(ctx)
	if got := db.historyAge(); got != 95*time.Hour {
		t.Fatalf("age %v with a store as large as the shortfall, want 95h", got)
	}
	if err := tr.health(); err != nil {
		t.Fatal("report not cleared once the store could be trimmed:", err)
	}
}

// TestTrimAllStreams checks that a shortened age reaches every history
// stream, including one created bare with a limit on messages per subject,
// as an earlier version left it, and that state streams get no age limit.
func TestTrimAllStreams(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	other := data.NewID()
	name := streamName(rootID, other)
	if _, err := db.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:              name,
		Subjects:          []string{streamCaptureSubject(rootID, other)},
		MaxMsgsPerSubject: 5000,
	}); err != nil {
		t.Fatal(err)
	}

	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return 5, 100, nil
	}, reportToStore(db))
	oldest := streamFirstTime(t, db, streamName(rootID, rootID))
	tr.now = func() time.Time { return oldest.Add(100 * time.Hour) }
	tr.pass(ctx)

	for _, n := range []string{name, streamName(rootID, rootID)} {
		cfg := streamConfig(t, db, n)
		if cfg.MaxAge != 95*time.Hour {
			t.Errorf("%v keeps %v, want 95h", n, cfg.MaxAge)
		}
		if cfg.MaxMsgsPerSubject > 0 {
			t.Errorf("%v still limits messages per subject to %v", n, cfg.MaxMsgsPerSubject)
		}
	}
	for _, n := range []string{
		client.StateStreamName(rootID, other),
		client.StateStreamName(rootID, rootID),
	} {
		cfg := streamConfig(t, db, n)
		if cfg.MaxAge != 0 || cfg.MaxMsgsPerSubject != 1 {
			t.Errorf("%v has age %v and %v messages per subject, want no age and 1",
				n, cfg.MaxAge, cfg.MaxMsgsPerSubject)
		}
	}
}

// TestTrimRestart checks that the trimmer saves nothing: a start sets every
// history stream back to the configured age.
func TestTrimRestart(t *testing.T) {
	dir := t.TempDir()
	ns, nc := newTestNatsServer(t, dir)
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxAge: 200 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	name := streamName(rootID, rootID)

	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return 5, 100, nil
	}, reportToStore(db))
	oldest := streamFirstTime(t, db, name)
	tr.now = func() time.Time { return oldest.Add(100 * time.Hour) }
	tr.pass(ctx)
	if got := streamConfig(t, db, name).MaxAge; got != 95*time.Hour {
		t.Fatalf("stream keeps %v before the restart, want 95h", got)
	}

	nc.Close()
	ns.Shutdown()
	ns.WaitForShutdown()

	ns, nc = newTestNatsServer(t, dir)
	defer func() {
		nc.Close()
		ns.Shutdown()
	}()

	db, err = NewJetStreamDb(nc, "", JsConfig{MaxAge: 200 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if got := db.historyAge(); got != 200*time.Hour {
		t.Fatalf("age %v after the restart, want the configured 200h", got)
	}

	stop := make(chan struct{})
	done := make(chan struct{})
	tr = newTrimmer(db, nil, nil, reportToStore(db))
	go func() {
		tr.run(stop)
		close(done)
	}()
	stateWait(t, "the configured age on the stream", func() bool {
		return streamConfig(t, db, name).MaxAge == 200*time.Hour &&
			storeAgePoint(db) == 200*time.Hour
	})
	close(stop)
	<-done
}

// TestTrimExpiry runs the trimmer against NATS in real time, with ages of
// seconds. The history shrinks, every write succeeds, and a value written
// once is still the current value, at once and after a restart.
func TestTrimExpiry(t *testing.T) {
	dir := t.TempDir()
	ns, nc := newTestNatsServer(t, dir)
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	name := streamName(rootID, rootID)

	if err := db.nodePoints(rootID, data.Points{
		data.NewPointString(data.PointTypeDescription, "", "pump house")}); err != nil {
		t.Fatal(err)
	}

	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return 5, 100, nil
	}, reportToStore(db))
	tr.floor = 500 * time.Millisecond
	tr.slack = 100 * time.Millisecond

	// two seconds of history, then passes while writes continue
	write := func(i int) {
		t.Helper()
		err := db.nodePoints(rootID, data.Points{
			data.NewPointFloat(data.PointTypeValue, "", float64(i))})
		if err != nil {
			t.Fatalf("write %v refused: %v", i, err)
		}
	}
	i := 0
	for start := time.Now(); time.Since(start) < 2*time.Second; i++ {
		write(i)
		time.Sleep(10 * time.Millisecond)
	}
	written := i

	for start := time.Now(); time.Since(start) < 20*time.Second && tr.health() == nil; i++ {
		write(i)
		if i%10 == 0 {
			tr.pass(ctx)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tr.health() == nil {
		t.Fatalf("the trimmer did not reach the floor, age %v", db.historyAge())
	}
	if got := db.historyAge(); got != tr.floor {
		t.Fatalf("age %v at the floor, want %v", got, tr.floor)
	}

	// NATS removed the history older than the age, the description's only
	// message included
	time.Sleep(time.Second)
	s, err := db.js.Stream(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.State.Msgs >= uint64(written) {
		t.Fatalf("history holds %v messages, more than the first two seconds held", info.State.Msgs)
	}
	desc := nodePointSubject(rootID, rootID, rootID, data.PointTypeDescription, "")
	if _, err := s.GetLastMsgForSubject(ctx, desc); err == nil {
		t.Fatal("the description is still in the history; the test proves nothing")
	}
	if got := stateText(t, db, client.StateStreamName(rootID, rootID), desc); got != "pump house" {
		t.Fatalf("the description is %q in the state stream, want pump house", got)
	}

	nc.Close()
	ns.Shutdown()
	ns.WaitForShutdown()

	ns, nc = newTestNatsServer(t, dir)
	defer func() {
		nc.Close()
		ns.Shutdown()
	}()
	db, err = NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := db.getNodes(nil, "root", rootID, "", false)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("root after restart: %v nodes, error %v", len(nodes), err)
	}
	if got := nodes[0].Desc(); got != "pump house" {
		t.Fatalf("description after restart is %q, want pump house", got)
	}
}

// TestHistoryPolicySeedsFirst covers the first start after an upgrade: a
// stream whose only limit was messages per subject gets its state stream
// before its age limit, so no current value depends on the history.
func TestHistoryPolicySeedsFirst(t *testing.T) {
	db, cleanup := newTestJsDb(t)
	defer cleanup()
	ctx := context.Background()

	b, o := "B1", "O1"
	history, err := db.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:              streamName(b, o),
		Subjects:          []string{streamCaptureSubject(b, o)},
		MaxMsgsPerSubject: 20000,
	})
	if err != nil {
		t.Fatal(err)
	}
	subject := nodePointSubject(b, o, "N1", data.PointTypeDescription, "")
	if _, err := db.js.Publish(ctx, subject, textPayload(data.PointTypeDescription, "idle")); err != nil {
		t.Fatal(err)
	}

	if err := db.applyHistoryPolicy(ctx, history); err != nil {
		t.Fatal("applyHistoryPolicy:", err)
	}

	cfg := streamConfig(t, db, streamName(b, o))
	if cfg.MaxAge != defaultMaxAge || cfg.MaxMsgsPerSubject > 0 ||
		cfg.Compression != jetstream.S2Compression {
		t.Errorf("history has age %v, %v messages per subject, compression %v",
			cfg.MaxAge, cfg.MaxMsgsPerSubject, cfg.Compression)
	}
	if got := stateText(t, db, client.StateStreamName(b, o), subject); got != "idle" {
		t.Errorf("the state stream holds %q, want idle", got)
	}
}

func TestAgeString(t *testing.T) {
	for _, c := range []struct {
		age  time.Duration
		want string
	}{
		{0, "without limit"},
		{90 * time.Minute, "1h30m0s"},
		{24 * time.Hour, "1d"},
		{365 * 24 * time.Hour, "365d"},
		{36 * time.Hour, "1d12h0m0s"},
	} {
		if got := ageString(c.age); got != c.want {
			t.Errorf("ageString(%v) = %q, want %q", c.age, got, c.want)
		}
	}
}

// TestTrimHistory covers what siot store trim runs: a dry run reports and
// changes nothing, a run removes the history older than the age and keeps
// every current value, and a stream without a seeded state stream is left
// alone.
func TestTrimHistory(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()
	ctx := context.Background()

	db, err := NewJetStreamDb(nc, "", JsConfig{})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	name := streamName(rootID, rootID)

	// a history stream as an earlier version left it, never seeded; it is
	// for another boundary, so this store does not seed it
	foreign, other := data.NewID(), data.NewID()
	bare := streamName(foreign, other)
	if _, err := db.js.CreateStream(ctx, jetstream.StreamConfig{
		Name:     bare,
		Subjects: []string{streamCaptureSubject(foreign, other)},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.js.Publish(ctx,
		nodePointSubject(foreign, other, "N1", data.PointTypeValue, ""),
		textPayload(data.PointTypeValue, "old")); err != nil {
		t.Fatal(err)
	}

	if err := db.nodePoints(rootID, data.Points{
		data.NewPointString(data.PointTypeDescription, "", "pump house")}); err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := db.nodePoints(rootID, data.Points{
			data.NewPointFloat(data.PointTypeValue, "", float64(i))}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * time.Second)
	for i := range 5 {
		if err := db.nodePoints(rootID, data.Points{
			data.NewPointFloat(data.PointTypeValue, "", float64(100+i))}); err != nil {
			t.Fatal(err)
		}
	}

	msgs := func(n string) uint64 {
		t.Helper()
		s, err := db.js.Stream(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		info, err := s.Info(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return info.State.Msgs
	}
	before := msgs(name)

	var lines []string
	report := func(l string) { lines = append(lines, l) }
	reported := func(want string) bool {
		for _, l := range lines {
			if strings.Contains(l, want) {
				return true
			}
		}
		return false
	}

	const age = time.Second
	if err := TrimHistory(ctx, db.js, age, true, report); err != nil {
		t.Fatal("dry run:", err)
	}
	if got := msgs(name); got != before {
		t.Fatalf("a dry run left %v of %v messages", got, before)
	}
	if got := streamConfig(t, db, name).MaxAge; got != defaultMaxAge {
		t.Fatalf("a dry run set the age to %v", got)
	}
	if !reported(name+": ") || !reported("are older than") {
		t.Fatalf("the dry run did not report the stream: %q", lines)
	}
	if !reported(bare + ": skipped") {
		t.Fatalf("the stream without a state stream was not skipped: %q", lines)
	}

	lines = nil
	if err := TrimHistory(ctx, db.js, age, false, report); err != nil {
		t.Fatal("trim:", err)
	}
	stateWait(t, "NATS to remove the old history", func() bool {
		return msgs(name) <= 5
	})
	if got := msgs(bare); got != 1 {
		t.Fatalf("the skipped stream holds %v messages, want 1", got)
	}
	desc := nodePointSubject(rootID, rootID, rootID, data.PointTypeDescription, "")
	if got := stateText(t, db, client.StateStreamName(rootID, rootID), desc); got != "pump house" {
		t.Fatalf("the description is %q in the state stream, want pump house", got)
	}

	if err := TrimHistory(ctx, db.js, 0, false, report); err == nil {
		t.Fatal("an age of zero was accepted")
	}
}
