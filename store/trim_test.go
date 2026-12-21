package store

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/data"
)

// newLimitedNatsServer starts a server whose JetStream store is limited to
// maxStore bytes.
func newLimitedNatsServer(t *testing.T, dir string, maxStore int64) (*server.Server, *nats.Conn) {
	t.Helper()
	ns, err := server.NewServer(&server.Options{
		Port:              -1,
		JetStream:         true,
		JetStreamMaxStore: maxStore,
		StoreDir:          dir,
		NoSigs:            true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("NATS server did not start")
	}
	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	return ns, nc
}

func jszUsage(ns *server.Server) UsageFunc {
	return func() (uint64, uint64, error) {
		j, err := ns.Jsz(nil)
		if err != nil {
			return 0, 0, err
		}
		return j.Store, uint64(j.Config.MaxStore), nil
	}
}

// saveToStore writes the cap point straight to the store, as the store's
// point handler does for client.SendNodePoint.
func saveToStore(db *DbJetStream) func(int64) error {
	return func(c int64) error {
		return db.nodePoints(db.rootNodeID(), data.Points{
			data.NewPointFloat(data.PointTypeStoreMsgsPerSubject, "", float64(c))})
	}
}

func streamMaxMsgs(t *testing.T, db *DbJetStream, name string) int64 {
	t.Helper()
	s, err := db.js.Stream(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info.Config.MaxMsgsPerSubject
}

// TestTrimStoreLimit writes far more history than the store holds. The
// trimmer lowers the cap as the store nears its limit, so every write
// succeeds and a point written once survives.
func TestTrimStoreLimit(t *testing.T) {
	ns, nc := newLimitedNatsServer(t, t.TempDir(), 2*1024*1024)
	defer ns.Shutdown()
	defer nc.Close()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 2000})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	tr := newTrimmer(db, jszUsage(ns), nil, saveToStore(db))

	if err := db.nodePoints(rootID, data.Points{
		data.NewPointString(data.PointTypeDescription, "", "pump house")}); err != nil {
		t.Fatal(err)
	}

	text := strings.Repeat("x", 1024)
	for i := 0; i < 6000; i++ {
		err := db.nodePoints(rootID, data.Points{
			data.NewPointString("fill", strconv.Itoa(i%4), text)})
		if err != nil {
			t.Fatalf("write %v refused at %v points per subject: %v",
				i, db.maxMsgsForStream(""), err)
		}
		if i%10 == 0 {
			tr.pass()
		}
	}

	c := db.maxMsgsForStream("")
	if c >= 2000 || c < trimFloor {
		t.Fatal("cap not lowered:", c)
	}
	if got := streamMaxMsgs(t, db, streamName(rootID, rootID)); got != c {
		t.Fatalf("stream holds %v points per subject, want %v", got, c)
	}
	if got := db.msgCapPoint(); got != c {
		t.Fatalf("storeMsgsPerSubject point is %v, want %v", got, c)
	}
	if n := streamSubjectCount(t, db, streamName(rootID, rootID),
		"inst.*.*."+rootID+".p.description.>"); n != 1 {
		t.Fatal("description point lost, messages:", n)
	}
	if err := tr.health(); err != nil {
		t.Fatal("trimmer reported:", err)
	}
}

// TestTrimDiskFloor runs the trimmer against a disk that stays nearly
// full. It stops at the floor and reports it, then clears the report, and
// keeps the cap, once space is freed.
func TestTrimDiskFloor(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 1000})
	if err != nil {
		t.Fatal(err)
	}

	free := uint64(5)
	disk := func() (uint64, uint64, error) { return free, 100, nil }
	tr := newTrimmer(db, nil, disk, saveToStore(db))

	want := []int64{750, 562, 421, 315, 236, 177, 132, 100}
	for _, w := range want {
		tr.pass()
		if got := db.maxMsgsForStream(""); got != w {
			t.Fatalf("cap %v, want %v", got, w)
		}
		if err := tr.health(); err != nil {
			t.Fatalf("reported %v before the floor", err)
		}
	}

	tr.pass()
	if tr.health() == nil {
		t.Fatal("no report at the floor")
	}

	// between the thresholds nothing changes
	free = 12
	tr.pass()
	if tr.health() == nil {
		t.Fatal("report cleared before space was freed")
	}

	free = 20
	tr.pass()
	if err := tr.health(); err != nil {
		t.Fatal("report not cleared:", err)
	}
	if got := db.maxMsgsForStream(""); got != trimFloor {
		t.Fatal("cap raised by the trimmer:", got)
	}
}

// TestTrimAllStreams checks that a lowered cap reaches every stream,
// including one created bare, as the sync pumps create replica streams.
func TestTrimAllStreams(t *testing.T) {
	ns, nc := newTestNatsServer(t, t.TempDir())
	defer ns.Shutdown()
	defer nc.Close()

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 1000})
	if err != nil {
		t.Fatal(err)
	}
	other := data.NewID()
	name := streamName(db.rootNodeID(), other)
	if _, err := db.js.CreateStream(context.Background(), jetstream.StreamConfig{
		Name:     name,
		Subjects: []string{streamCaptureSubject(db.rootNodeID(), other)},
	}); err != nil {
		t.Fatal(err)
	}

	free := uint64(5)
	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return free, 100, nil
	}, saveToStore(db))
	tr.pass()

	if got := streamMaxMsgs(t, db, name); got != 750 {
		t.Fatalf("replica stream holds %v points per subject, want 750", got)
	}
}

// TestTrimRestartAndEdit checks that a lowered cap holds across a restart,
// that a lower configured value wins, and that editing the point raises
// the cap on every stream.
func TestTrimRestartAndEdit(t *testing.T) {
	dir := t.TempDir()
	ns, nc := newTestNatsServer(t, dir)

	db, err := NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 1000})
	if err != nil {
		t.Fatal(err)
	}
	rootID := db.rootNodeID()
	tr := newTrimmer(db, nil, func() (uint64, uint64, error) {
		return 5, 100, nil
	}, saveToStore(db))
	tr.pass()
	if got := db.msgCapPoint(); got != 750 {
		t.Fatal("point not saved:", got)
	}

	nc.Close()
	ns.Shutdown()
	ns.WaitForShutdown()

	ns, nc = newTestNatsServer(t, dir)
	defer func() {
		nc.Close()
		ns.Shutdown()
	}()

	db, err = NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if got := db.maxMsgsForStream(""); got != 750 {
		t.Fatalf("cap after restart %v, want 750", got)
	}
	if got := streamMaxMsgs(t, db, streamName(rootID, rootID)); got != 750 {
		t.Fatalf("stream after restart holds %v, want 750", got)
	}

	low, err := NewJetStreamDb(nc, "", JsConfig{MaxMsgsPerSubject: 50})
	if err != nil {
		t.Fatal(err)
	}
	if got := low.maxMsgsForStream(""); got != 50 {
		t.Fatalf("cap with a lower configured value %v, want 50", got)
	}

	// an edit in the UI raises the cap, never above the configured value
	tr = newTrimmer(db, nil, nil, saveToStore(db))
	for _, c := range []struct{ point, want int64 }{{900, 900}, {5000, 1000}} {
		if err := saveToStore(db)(c.point); err != nil {
			t.Fatal(err)
		}
		tr.pass()
		if got := streamMaxMsgs(t, db, streamName(rootID, rootID)); got != c.want {
			t.Fatalf("point %v: stream holds %v, want %v", c.point, got, c.want)
		}
	}
}

func TestInsufficientResources(t *testing.T) {
	err := &jetstream.APIError{Code: 503, ErrorCode: 10023,
		Description: "insufficient resources"}
	if !insufficientResources(err) {
		t.Fatal("10023 not recognized")
	}
	if insufficientResources(os.ErrClosed) {
		t.Fatal("other error recognized")
	}
}
