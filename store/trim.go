package store

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/data"
)

// The trimmer keeps the store inside its JetStream limit and the disk from
// filling. Under pressure it lowers the per-subject history of every stream
// by 25% a pass until the pressure clears. Each subject keeps its newest
// messages, so current state is never lost (ADR-7).
const (
	trimPeriod = 15 * time.Second
	// trimFloor is the lowest per-subject history the trimmer sets
	trimFloor = 100
	// a pass that runs early because a write was refused waits at least
	// this long after the last one, so a burst of refused writes does not
	// lower the cap several times before the store has caught up
	trimKickGap = 2 * time.Second

	// pressure starts above 85% of the JetStream limit or below 10% free
	// disk, and clears below 75% and above 15%
	trimStartUsed = 0.85
	trimClearUsed = 0.75
	trimStartFree = 0.10
	trimClearFree = 0.15
)

// UsageFunc reports the bytes the JetStream store holds and its limit.
type UsageFunc func() (used, limit uint64, err error)

// DiskFunc reports the free and total bytes of the disk the store is on.
type DiskFunc func() (free, total uint64, err error)

type trimmer struct {
	db     *DbJetStream
	usage  UsageFunc
	disk   DiskFunc
	period time.Duration
	// save writes the cap to the storeMsgsPerSubject root point
	save func(int64) error

	active  bool
	lastRun time.Time
	// point is the storeMsgsPerSubject value last seen or written, so an
	// edit can be told from the trimmer's own write
	point int64
	// unsaved is set while a lowered cap has not been written to the point
	unsaved bool
	// usageErr and diskErr are logged once each
	usageErr, diskErr bool

	mu sync.Mutex
	// stuck is set while the store is under pressure and cannot trim
	// further; see health
	stuck error
}

// msgCapPoint reads the storeMsgsPerSubject point on the root node; 0 when
// it is not set.
func (db *DbJetStream) msgCapPoint() int64 {
	pts := db.cachedNodePoints(db.meta.RootID)
	v, ok := pts.Value(data.PointTypeStoreMsgsPerSubject, "")
	if !ok || v <= 0 {
		return 0
	}
	return int64(v)
}

// initMsgCap sets the cap from the storeMsgsPerSubject point at startup, so
// streams keep a cap that was lowered before a restart.
func (db *DbJetStream) initMsgCap() {
	db.msgCap.Store(db.msgCapPoint())
	if c := db.maxMsgsForStream(""); c != db.configuredMaxMsgs() {
		log.Printf("STORE: retention: %v points per subject, from the "+
			"storeMsgsPerSubject point", c)
	}
}

// kickTrim asks the trimmer for a pass now. It is called when a write was
// refused because the store reached its limit.
func (db *DbJetStream) kickTrim() {
	select {
	case db.trimKick <- struct{}{}:
	default:
	}
}

// insufficientResources reports whether a write was refused because the
// store reached its limit (JetStream error 10023).
func insufficientResources(err error) bool {
	var apiErr *jetstream.APIError
	return errors.As(err, &apiErr) && apiErr.ErrorCode == 10023
}

func newTrimmer(db *DbJetStream, usage UsageFunc, disk DiskFunc,
	save func(int64) error) *trimmer {
	return &trimmer{
		db:     db,
		usage:  usage,
		disk:   disk,
		save:   save,
		period: trimPeriod,
		point:  db.msgCapPoint(),
	}
}

// run passes at once, then every period and when a write is refused, until
// stop is closed. The first pass applies the cap to every stream.
func (t *trimmer) run(stop <-chan struct{}) {
	tick := time.NewTicker(t.period)
	defer tick.Stop()

	t.applyAll()
	for {
		t.pass()
		select {
		case <-stop:
			return
		case <-tick.C:
		case <-t.db.trimKick:
			if wait := trimKickGap - time.Since(t.lastRun); wait > 0 {
				select {
				case <-stop:
					return
				case <-time.After(wait):
				}
			}
		}
	}
}

// pass applies an edit of the point, then lowers the cap if the store is
// under pressure.
func (t *trimmer) pass() {
	t.lastRun = time.Now()
	t.followPoint()

	used, limit, uerr := t.measureUsage()
	free, total, derr := t.measureDisk()

	usedHigh := uerr == nil && limit > 0 && float64(used) > trimStartUsed*float64(limit)
	usedLow := uerr != nil || limit == 0 || float64(used) < trimClearUsed*float64(limit)
	freeLow := derr == nil && total > 0 && float64(free) < trimStartFree*float64(total)
	freeHigh := derr != nil || total == 0 || float64(free) > trimClearFree*float64(total)

	var space []string
	if uerr == nil {
		space = append(space, fmt.Sprintf("store %v of %v", mb(used), mb(limit)))
	}
	if derr == nil {
		space = append(space, fmt.Sprintf("disk %v free of %v", mb(free), mb(total)))
	}
	why := strings.Join(space, ", ")

	switch {
	case usedHigh || freeLow:
		t.active = true
	case usedLow && freeHigh:
		if t.active {
			log.Printf("STORE: trimming done, %v: %v points per subject",
				why, t.db.maxMsgsForStream(""))
		}
		t.active = false
		t.setStuck(nil)
	}

	if t.active {
		t.lower(why)
	}

	if t.unsaved {
		t.saveCap()
	}
}

func (t *trimmer) measureUsage() (uint64, uint64, error) {
	if t.usage == nil {
		return 0, 0, errors.New("no usage")
	}
	used, limit, err := t.usage()
	if err != nil && !t.usageErr {
		log.Println("STORE: trimmer cannot read JetStream usage:", err)
	}
	t.usageErr = err != nil
	return used, limit, err
}

func (t *trimmer) measureDisk() (uint64, uint64, error) {
	if t.disk == nil {
		return 0, 0, errors.New("no disk")
	}
	free, total, err := t.disk()
	if err != nil && !t.diskErr {
		log.Println("STORE: trimmer cannot read free disk space:", err)
	}
	t.diskErr = err != nil
	return free, total, err
}

// lower takes the cap down by 25%, not below trimFloor, and applies it to
// every stream. At the floor it stops and reports through health.
func (t *trimmer) lower(why string) {
	cur := t.db.maxMsgsForStream("")
	if cur == 0 {
		t.setStuck(fmt.Errorf("store short of space and per-subject history is " +
			"unlimited, so it cannot be trimmed; set storeMsgsPerSubject"))
		return
	}
	if cur <= trimFloor {
		t.setStuck(fmt.Errorf("store short of space with history at %v points "+
			"per subject", cur))
		return
	}

	next := cur * 3 / 4
	if next < trimFloor {
		next = trimFloor
	}
	t.db.msgCap.Store(next)
	log.Printf("STORE: trimming, %v: %v -> %v points per subject", why, cur, next)
	t.applyAll()
	t.point = next
	t.unsaved = true
}

// followPoint applies an edit of the storeMsgsPerSubject point. A cap the
// trimmer has not saved yet takes precedence, so a point that still holds
// the older value does not undo it.
func (t *trimmer) followPoint() {
	if t.unsaved {
		return
	}
	p := t.db.msgCapPoint()
	if p == t.point {
		return
	}
	t.point = p
	before := t.db.maxMsgsForStream("")
	t.db.msgCap.Store(p)
	after := t.db.maxMsgsForStream("")
	if after == before {
		return
	}
	log.Printf("STORE: storeMsgsPerSubject changed: %v -> %v points per subject",
		before, after)
	t.applyAll()
}

// saveCap writes the cap to the root point, so it holds across a restart
// and shows upstream. A failed write is retried on the next pass.
func (t *trimmer) saveCap() {
	c := t.db.msgCap.Load()
	if err := t.save(c); err != nil {
		log.Println("STORE: trimmer could not save storeMsgsPerSubject, "+
			"will retry:", err)
		return
	}
	t.point = c
	t.unsaved = false
}

// applyAll sets the cap on every stream that does not have it. NATS drops
// the oldest messages of any subject holding more.
func (t *trimmer) applyAll() {
	want := t.db.maxMsgsForStream("")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	lister := t.db.js.ListStreams(ctx, jetstream.WithStreamListSubject("inst.>"))
	for si := range lister.Info() {
		if si.Config.MaxMsgsPerSubject == want {
			continue
		}
		cfg := si.Config
		cfg.MaxMsgsPerSubject = want
		if _, err := t.db.js.UpdateStream(ctx, cfg); err != nil {
			log.Printf("STORE: error setting history on %v: %v", cfg.Name, err)
		}
	}
	if err := lister.Err(); err != nil {
		log.Println("STORE: error listing streams to trim:", err)
	}
}

// setStuck records, and logs once, that the store is short of space and the
// trimmer can do no more; nil clears it.
func (t *trimmer) setStuck(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err != nil && t.stuck == nil {
		log.Println("STORE:", err)
	}
	t.stuck = err
}

// health reports a store under pressure that the trimmer cannot relieve.
func (t *trimmer) health() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stuck
}

func mb(b uint64) string {
	return fmt.Sprintf("%.1f MB", float64(b)/1e6)
}
