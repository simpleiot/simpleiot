package store

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

// History is kept by age: every history stream has the same age limit, and
// the NATS server removes what is older, from the oldest end of the stream.
// Current values are in the state streams (see state.go), which have no age
// limit, so the limit never removes one.
//
// The trimmer keeps the disk from filling. When free space is short it
// shortens the age by one small step, waits for NATS to remove what is now
// too old, and checks again. A store fills slowly, so the trimmer acts
// slowly and stays simple. It saves nothing: an age is an absolute limit, so
// setting it again after a restart removes nothing more.
const (
	// defaultMaxAge is how long history is kept when no age is configured
	defaultMaxAge = 365 * 24 * time.Hour

	trimPeriod = time.Minute
	// trimStep is the share of the age one pass removes
	trimStep = 0.05
	// trimFloor is the shortest age the trimmer sets
	trimFloor = time.Hour
	// trimSlack is how much older than the age limit the oldest message
	// may be before NATS counts as still removing messages
	trimSlack = 10 * time.Second

	// policyTimeout is how long a stream may take to accept a new age
	policyTimeout = 2 * time.Minute

	// pressure starts below 10% free disk and clears above 15%
	trimStartFree = 0.10
	trimClearFree = 0.15
)

// UsageFunc reports the bytes the JetStream store holds: as NATS counts
// them, before compression, and as files on disk.
type UsageFunc func() (counted, onDisk uint64, err error)

// DiskFunc reports the free and total bytes of the disk the store is on.
type DiskFunc func() (free, total uint64, err error)

// configuredAge resolves the configured history age; 0 means unlimited.
func (db *DbJetStream) configuredAge() time.Duration {
	switch {
	case db.cfg.MaxAge > 0:
		return db.cfg.MaxAge
	case db.cfg.MaxAge < 0:
		return 0
	}
	return defaultMaxAge
}

// historyAge is the age limit in effect on every history stream: the
// configured age, or the shorter one the trimmer has set since this start.
// 0 means unlimited.
func (db *DbJetStream) historyAge() time.Duration {
	return time.Duration(db.age.Load())
}

// retentionDescription describes the configured retention for the log
// written at startup. It is resolved from a flag, an environment variable,
// and a default, and none of those is otherwise visible once the instance is
// running.
func (db *DbJetStream) retentionDescription() string {
	switch {
	case db.cfg.MaxAge > 0:
		return fmt.Sprintf("history kept %v; current values are always kept",
			ageString(db.cfg.MaxAge))
	case db.cfg.MaxAge < 0:
		return "history kept without limit"
	}
	return fmt.Sprintf("history kept %v (default); current values are always kept",
		ageString(defaultMaxAge))
}

// applyHistoryPolicy brings a history stream's age limit and compression in
// line with this instance's settings, and removes a limit on messages per
// subject left by a version that had one. These are settings about how this
// instance stores data on its own disk, so a replica follows them and not
// the originating instance's.
//
// The state stream comes first: until it holds the newest message of each
// subject, an old message in the history may be the only copy of a current
// value, and an age limit would remove it.
func (db *DbJetStream) applyHistoryPolicy(ctx context.Context, history jetstream.Stream) error {
	if _, err := db.ensureStateStream(ctx, history); err != nil {
		return err
	}

	info, err := history.Info(ctx)
	if err != nil {
		return err
	}
	cfg := info.Config

	age := db.historyAge()
	compression := db.compressionForStream(cfg.Name)
	if cfg.MaxAge == age && cfg.MaxMsgsPerSubject <= 0 && cfg.Compression == compression {
		return nil
	}

	// NATS removes what a shorter age makes too old before it answers,
	// which can take longer than the client waits by default
	ctx, cancel := context.WithTimeout(ctx, policyTimeout)
	defer cancel()

	setHistoryAge(&cfg, age)
	cfg.MaxMsgsPerSubject = -1
	cfg.Compression = compression
	if _, err := db.js.UpdateStream(ctx, cfg); err != nil {
		return fmt.Errorf("error applying storage policy to %v: %w", cfg.Name, err)
	}
	return nil
}

// setHistoryAge sets how long a history stream keeps messages, 0 for no
// limit.
func setHistoryAge(cfg *jetstream.StreamConfig, age time.Duration) {
	cfg.MaxAge = age
	// NATS refuses an age shorter than the window it checks for
	// duplicate message IDs in, two minutes unless set
	if age > 0 && cfg.Duplicates > age {
		cfg.Duplicates = age
	}
}

// trimWait is how long TrimHistory waits for NATS to remove what one stream
// holds past the age, and trimPoll how often it looks.
const (
	trimWait = time.Hour
	trimPoll = 2 * time.Second
)

// TrimHistory removes history older than age from every history stream the
// js context reaches, and waits until NATS has removed it. It is what siot
// store trim runs with siot stopped, and it sets the age as the trimmer
// does. A stream whose state stream does not yet hold every current value
// is left alone, since an old message may be the only copy of one. With
// dryRun it reports what each stream would lose and changes nothing. Each
// line of progress goes to report.
//
// The age stays on the streams until siot starts, which sets the configured
// age again and removes nothing.
func TrimHistory(ctx context.Context, js jetstream.JetStream, age time.Duration,
	dryRun bool, report func(string)) error {

	if age <= 0 {
		return errors.New("the age to trim to must be more than zero")
	}

	var names []string
	lister := js.StreamNames(ctx, jetstream.WithStreamListSubject("inst.>"))
	for name := range lister.Name() {
		names = append(names, name)
	}
	if err := lister.Err(); err != nil {
		return fmt.Errorf("error listing streams: %w", err)
	}
	if len(names) == 0 {
		report("the store holds no history streams")
	}

	for _, name := range names {
		if err := trimStream(ctx, js, name, age, dryRun, report); err != nil {
			return fmt.Errorf("%v: %w", name, err)
		}
	}
	return nil
}

func trimStream(ctx context.Context, js jetstream.JetStream, name string,
	age time.Duration, dryRun bool, report func(string)) error {

	history, err := js.Stream(ctx, name)
	if err != nil {
		return err
	}
	info := history.CachedInfo()

	boundary, origin, ok := streamBoundaryOrigin(info.Config)
	if !ok {
		return nil
	}
	state, err := js.Stream(ctx, client.StateStreamName(boundary, origin))
	if err != nil || state.CachedInfo().Config.Metadata[stateSeededKey] == "" {
		report(fmt.Sprintf("%v: skipped, its current values are not yet in a "+
			"state stream; start siot once to copy them", name))
		return nil
	}

	total := info.State.Msgs
	if total == 0 {
		report(fmt.Sprintf("%v: empty", name))
		return nil
	}

	// the messages a consumer starting at the cutoff has ahead of it are
	// the ones the age keeps
	cutoff := time.Now().Add(-age)
	c, err := history.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		DeliverPolicy:     jetstream.DeliverByStartTimePolicy,
		OptStartTime:      &cutoff,
		AckPolicy:         jetstream.AckNonePolicy,
		MemoryStorage:     true,
		InactiveThreshold: time.Minute,
	})
	if err != nil {
		return fmt.Errorf("error counting the messages to keep: %w", err)
	}
	kept := c.CachedInfo().NumPending
	_ = history.DeleteConsumer(ctx, c.CachedInfo().Name)
	if kept > total {
		kept = total
	}

	summary := fmt.Sprintf("%v: %v of %v messages are older than %v (oldest %v)",
		name, total-kept, total, ageString(age),
		info.State.FirstTime.Local().Format("2006-01-02 15:04"))
	if dryRun || kept == total {
		report(summary)
		return nil
	}
	report(summary + ", removing")

	cfg := info.Config
	setHistoryAge(&cfg, age)
	// NATS removes much of what is too old before it answers
	uctx, cancel := context.WithTimeout(ctx, trimWait)
	_, err = js.UpdateStream(uctx, cfg)
	cancel()
	if err != nil {
		return fmt.Errorf("error setting the age: %w", err)
	}

	deadline := time.Now().Add(trimWait)
	for {
		info, err := history.Info(ctx)
		if err != nil {
			return err
		}
		if info.State.Msgs == 0 || time.Since(info.State.FirstTime) <= age+trimSlack {
			report(fmt.Sprintf("%v: %v messages kept", name, info.State.Msgs))
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("NATS is still removing messages after %v", trimWait)
		}
		report(fmt.Sprintf("%v: %v messages left", name, info.State.Msgs))

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(trimPoll):
		}
	}
}

// applyHistoryPolicyAll applies the storage policy to every history stream.
func (db *DbJetStream) applyHistoryPolicyAll(ctx context.Context) {
	var names []string
	lister := db.js.StreamNames(ctx, jetstream.WithStreamListSubject("inst.>"))
	for name := range lister.Name() {
		names = append(names, name)
	}
	if err := lister.Err(); err != nil {
		log.Println("STORE: error listing streams:", err)
	}

	for _, name := range names {
		s, err := db.js.Stream(ctx, name)
		if err == nil {
			err = db.applyHistoryPolicy(ctx, s)
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("STORE: %v: %v", name, err)
		}
	}
}

type trimmer struct {
	db     *DbJetStream
	usage  UsageFunc
	disk   DiskFunc
	period time.Duration
	// report writes the age in effect to the storeAge root point
	report func(time.Duration) error

	// floor is the shortest age the trimmer sets, slack how much older
	// than the limit a message may be before NATS counts as still
	// removing messages, and now the clock; tests change them
	floor, slack time.Duration
	now          func() time.Time

	active bool
	// reported is the age last written to the point, -1 before the first
	reported time.Duration
	// diskErr is logged once
	diskErr bool

	mu sync.Mutex
	// stuck is set while the store is short of space and cannot trim
	// further; see health
	stuck error
}

func newTrimmer(db *DbJetStream, usage UsageFunc, disk DiskFunc,
	report func(time.Duration) error) *trimmer {
	return &trimmer{
		db:       db,
		usage:    usage,
		disk:     disk,
		report:   report,
		period:   trimPeriod,
		floor:    trimFloor,
		slack:    trimSlack,
		now:      time.Now,
		reported: -1,
	}
}

// run sets the configured age on every history stream, then checks for
// space every period until stop is closed. Setting the age at start removes
// nothing a running instance had not already removed, and the first check
// comes a full period later, so a start never begins with a trim.
func (t *trimmer) run(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()

	t.db.applyHistoryPolicyAll(ctx)
	t.reportAge()

	tick := time.NewTicker(t.period)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			t.pass(ctx)
		}
	}
}

// pass shortens the age by one step if the disk is short of space.
func (t *trimmer) pass(ctx context.Context) {
	free, total, err := t.measureDisk()

	freeLow := err == nil && total > 0 && float64(free) < trimStartFree*float64(total)
	freeHigh := err != nil || total == 0 || float64(free) > trimClearFree*float64(total)
	why := fmt.Sprintf("disk %v free of %v", mb(free), mb(total))

	switch {
	case freeLow:
		t.active = true
	case freeHigh:
		if t.active {
			log.Printf("STORE: trimming done, %v: history kept %v",
				why, ageString(t.db.historyAge()))
		}
		t.active = false
		t.setStuck(nil)
	}

	if t.active && t.worthTrimming(free, total) {
		// shorten reports again if it can do no more
		t.setStuck(nil)
		t.shorten(ctx, why)
	}

	t.reportAge()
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

// worthTrimming reports whether removing history could clear the pressure:
// whether the store holds at least as much as the disk is short of. When it
// does not, the space is held by something else, and shortening the history
// would lose it without making room. The trimmer then leaves the history
// alone and reports through health.
func (t *trimmer) worthTrimming(free, total uint64) bool {
	if t.usage == nil {
		return true
	}
	_, onDisk, err := t.usage()
	if err != nil {
		return true
	}

	need := uint64(trimClearFree * float64(total))
	if need <= free {
		return true
	}
	need -= free
	if onDisk >= need {
		return true
	}

	t.setStuck(fmt.Errorf("disk short of space, and the store is not what fills it: "+
		"%v free of %v, store %v on disk", mb(free), mb(total), mb(onDisk)))
	return false
}

// shorten takes the age down by one step, not below the floor, and sets it
// on every history stream. NATS then removes what is older. While NATS is
// still removing messages after the last step, it does nothing, so the age
// is never shortened again before the last step has taken effect. At the
// floor it stops and reports through health.
func (t *trimmer) shorten(ctx context.Context, why string) {
	// a stream that missed the last step gets it now
	t.db.applyHistoryPolicyAll(ctx)

	cur := t.db.historyAge()
	now := t.now()

	var oldest time.Time
	lister := t.db.js.ListStreams(ctx, jetstream.WithStreamListSubject("inst.>"))
	for si := range lister.Info() {
		if si.State.Msgs == 0 {
			continue
		}
		first := si.State.FirstTime
		if cur > 0 && now.Sub(first) > cur+t.slack {
			// NATS is still removing what the last step made too old
			return
		}
		if oldest.IsZero() || first.Before(oldest) {
			oldest = first
		}
	}
	if err := lister.Err(); err != nil {
		log.Println("STORE: error listing streams to trim:", err)
		return
	}

	// the age in effect: no history is older than the oldest message
	if oldest.IsZero() {
		t.setStuck(errors.New("store short of space and it holds no history to remove"))
		return
	}
	age := now.Sub(oldest)
	if cur > 0 && cur < age {
		age = cur
	}
	if age <= t.floor {
		t.setStuck(fmt.Errorf("store short of space with history at %v", ageString(age)))
		return
	}

	next := time.Duration(float64(age) * (1 - trimStep))
	if next > time.Minute {
		next = next.Round(time.Second)
	}
	if next < t.floor {
		next = t.floor
	}

	t.db.age.Store(int64(next))
	space := why
	if t.usage != nil {
		if counted, onDisk, err := t.usage(); err == nil {
			space = fmt.Sprintf("%v, store %v on disk, %v before compression",
				why, mb(onDisk), mb(counted))
		}
	}
	log.Printf("STORE: trimming, %v: history kept %v -> %v",
		space, ageString(age), ageString(next))

	t.db.applyHistoryPolicyAll(ctx)
}

// reportAge writes the age in effect to the storeAge root point when it has
// changed, so it shows on the instance and upstream. A failed write is
// retried on the next pass.
func (t *trimmer) reportAge() {
	age := t.db.historyAge()
	if age == t.reported {
		return
	}

	if t.reported < 0 {
		// the first report of this start: the point may hold it already
		pts := t.db.cachedNodePoints(t.db.meta.RootID)
		if v, ok := pts.Value(data.PointTypeStoreAge, ""); ok && v == age.Seconds() {
			t.reported = age
			return
		}
	}

	if err := t.report(age); err != nil {
		log.Println("STORE: trimmer could not save storeAge, will retry:", err)
		return
	}
	t.reported = age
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

// health reports a store short of space that the trimmer cannot relieve.
func (t *trimmer) health() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stuck
}

func mb(b uint64) string {
	return fmt.Sprintf("%.1f MB", float64(b)/1e6)
}

// ageString writes an age in days and hours, the units history is kept in.
func ageString(d time.Duration) string {
	if d <= 0 {
		return "without limit"
	}
	if d < time.Minute {
		return d.Round(time.Millisecond).String()
	}
	days := int(d / (24 * time.Hour))
	rest := (d % (24 * time.Hour)).Round(time.Minute)
	switch {
	case days == 0:
		return rest.String()
	case rest == 0:
		return fmt.Sprintf("%vd", days)
	}
	return fmt.Sprintf("%vd%v", days, rest)
}
