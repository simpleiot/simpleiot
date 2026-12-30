package store

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/store/record"
)

// This file applies recording policies: which of the points the store
// accepts are written to JetStream. A point that is not written is still
// merged into the point cache and fanned out, so reading its node returns it
// and every client sees it. See "Recording policy" in docs/ref/store.md.

const (
	// recordPeriodDefault is used by a policy with no recordPeriod
	recordPeriodDefault = 60 * time.Second
	// recordSamplePeriod is the longest gap between stored samples that no
	// policy covers
	recordSamplePeriod = 10 * time.Minute
	// fieldModePeriod is how long field mode stores every point
	fieldModePeriod = 15 * time.Minute
	// recordSweepPeriod is how often held samples are looked at
	recordSweepPeriod = time.Second
)

// pointID names a point of a node
type pointID struct {
	typ, key string
}

func idOf(p data.Point) pointID {
	if p.Key == "" {
		return pointID{p.Type, "0"}
	}
	return pointID{p.Type, p.Key}
}

// recordRule is what the policies say about the points of one type on one
// node
type recordRule struct {
	// remote is set when another instance owns the node
	remote bool
	// own is the policy the node sets for this type
	own *record.Settings
	// sample is set when the node says points of this type are samples
	sample bool
	// inherited is the policy for samples: the node's default, that of the
	// nearest node above it with one, or else the built-in one
	inherited *record.Settings
	// fieldUntil is when field mode ends, on the node or one above it;
	// zero when it is off
	fieldUntil time.Time
}

// settings returns the policy for a point of the rule's type, nil when every
// point is stored. sample says the sender marked it as one.
func (r recordRule) settings(sample bool) *record.Settings {
	switch {
	case r.remote:
		return nil
	case r.own != nil:
		return r.own
	case sample || r.sample:
		return r.inherited
	}
	return nil
}

// recordEntry is the filter for one point
type recordEntry struct {
	filter   record.Filter
	settings *record.Settings
	// sample is whether the last point was marked as a sample, so the
	// policy can be worked out again when no point is at hand
	sample bool
	// held is set while the node's current value is a sample that is not
	// stored yet. The sample itself is in the point cache.
	held bool
}

// recorder holds the filters, and the rules worked out from the policies on
// the nodes
type recorder struct {
	// now is the clock, which a test can set
	now func() time.Time

	// policyGen counts changes to the policies
	policyGen atomic.Uint64

	// nodeLocks order the writes to a node, so a held sample is never
	// written after the point that replaced it
	nodeLocks [64]sync.Mutex

	mu       sync.Mutex
	entries  map[string]map[pointID]recordEntry
	rules    map[string]map[string]recordRule
	rulesGen uint64
	// sweptGen is the generation the entries were last checked against
	sweptGen uint64
	// conflicts holds the nodes whose parents were reported to disagree
	conflicts map[string]bool
	// fieldModes holds the nodes with field mode on
	fieldModes map[string]fieldMode
}

// fieldMode is when field mode was turned on, by the point's time, and when it
// ends by the clock of this instance
type fieldMode struct {
	set   int64
	until time.Time
}

func newRecorder() *recorder {
	return &recorder{
		now:       time.Now,
		entries:   make(map[string]map[pointID]recordEntry),
		rules:     make(map[string]map[string]recordRule),
		conflicts: make(map[string]bool),

		fieldModes: make(map[string]fieldMode),
	}
}

// fieldModeUntil returns when the field mode a node's point turns on ends, or
// zero when the point turns it off. A point from a clock that is ahead counts
// from when it is first seen, so field mode never lasts longer.
func (r *recorder) fieldModeUntil(id string, p data.Point) time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p.Val() == 0 || p.Tombstone%2 == 1 {
		delete(r.fieldModes, id)
		return time.Time{}
	}
	m, ok := r.fieldModes[id]
	if !ok || m.set != p.Time.UnixNano() {
		start := p.Time
		if now := r.now(); start.After(now) {
			start = now
		}
		m = fieldMode{p.Time.UnixNano(), start.Add(fieldModePeriod)}
		r.fieldModes[id] = m
	}
	return m.until
}

func (r *recorder) nodeLock(id string) *sync.Mutex {
	h := uint32(2166136261)
	for i := 0; i < len(id); i++ {
		h = (h ^ uint32(id[i])) * 16777619
	}
	return &r.nodeLocks[h%uint32(len(r.nodeLocks))]
}

func (r *recorder) get(id string, pt pointID) (recordEntry, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id][pt]
	return e, ok
}

func (r *recorder) put(id string, pt pointID, e recordEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m := r.entries[id]
	if m == nil {
		m = make(map[pointID]recordEntry)
		r.entries[id] = m
	}
	m[pt] = e
}

func (r *recorder) drop(id string, pt pointID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	m, ok := r.entries[id]
	if !ok {
		return
	}
	delete(m, pt)
	if len(m) == 0 {
		delete(r.entries, id)
	}
}

// count returns how many points have a filter
func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, m := range r.entries {
		n += len(m)
	}
	return n
}

// reset forgets everything, for a store that is wiped
func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = make(map[string]map[pointID]recordEntry)
	r.rules = make(map[string]map[string]recordRule)
	r.conflicts = make(map[string]bool)
	r.fieldModes = make(map[string]fieldMode)
}

// recordGen identifies the policies and the tree the rules were worked out
// from. Both only count up, so the sum changes when either does.
func (db *DbJetStream) recordGen() uint64 {
	return db.rec.policyGen.Load() + db.edgeCache.Generation()
}

// recordRule returns what the policies say about points of a type on a node.
// It is worked out once and kept until a policy or an edge changes, so a
// point costs two map lookups.
func (db *DbJetStream) recordRule(id, typ string) recordRule {
	r := db.rec
	// read before the rule is worked out: a change made meanwhile leaves the
	// rule filed under a generation that is already past
	gen := db.recordGen()

	r.mu.Lock()
	if r.rulesGen != gen {
		r.rules = make(map[string]map[string]recordRule)
		r.rulesGen = gen
	}
	rule, ok := r.rules[id][typ]
	r.mu.Unlock()
	if ok {
		return rule
	}

	rule, err := db.resolveRecordRule(id, typ)
	if err != nil {
		// store the point rather than risk losing it, and try again at
		// the next one
		log.Printf("STORE: error reading the recording policy of node %v: %v", id, err)
		return recordRule{}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rulesGen == gen {
		m := r.rules[id]
		if m == nil {
			m = make(map[string]recordRule)
			r.rules[id] = m
		}
		m[typ] = rule
	}

	return rule
}

// policyPoints returns a node's points, read from the store if the cache does
// not hold them yet
func (db *DbJetStream) policyPoints(id string) (data.Points, error) {
	owner := db.edgeCache.OwningBoundary(id, db.meta.RootID)
	if err := db.ensureNodePointsCached(owner, id); err != nil {
		return nil, err
	}
	db.pointMu.RLock()
	defer db.pointMu.RUnlock()
	// entries are replaced rather than written in place, so the slice is
	// safe to read without the lock
	return db.pointCache[id], nil
}

func (db *DbJetStream) resolveRecordRule(id, typ string) (recordRule, error) {
	self := db.meta.RootID
	if db.edgeCache.OwningBoundary(id, self) != self {
		return recordRule{remote: true}, nil
	}

	pts, err := db.policyPoints(id)
	if err != nil {
		return recordRule{}, err
	}

	var rule recordRule
	rule.own = policyFor(pts, typ, typ)
	if v, ok := policyPoint(pts, data.PointTypeRecordPolicy, typ); ok {
		rule.sample = v.Txt() == data.PointValueRecordSample
	}

	rule.inherited = policyFor(pts, "0", typ)
	if rule.inherited == nil {
		rule.inherited, err = db.inheritedPolicy(id, typ)
	}
	if rule.inherited == nil {
		// keep the shape of a signal unless a policy says otherwise
		rule.inherited = &record.Settings{Mode: record.Slope, Period: recordSamplePeriod}
	}

	if err != nil {
		return rule, err
	}

	rule.fieldUntil, err = db.fieldUntil(id)
	return rule, err
}

// fieldUntil returns when field mode ends on a node, which is the latest of
// its own and those of the nodes above it, or zero when all are off.
func (db *DbJetStream) fieldUntil(id string) (time.Time, error) {
	var until time.Time
	visited := map[string]bool{id: true}
	for level := []string{id}; len(level) > 0; level = db.levelAbove(level, visited) {
		for _, n := range level {
			pts, err := db.policyPoints(n)
			if err != nil {
				return until, err
			}
			if p, ok := pts.Find(data.PointTypeFieldMode, ""); ok {
				if u := db.rec.fieldModeUntil(n, p); u.After(until) {
					until = u
				}
			}
		}
	}
	return until, nil
}

// levelAbove returns the parents of some nodes that are not in visited, in
// order of their IDs, and adds them to it. It follows the edges that say where
// a node lives, and ends at this instance's root.
func (db *DbJetStream) levelAbove(level []string, visited map[string]bool) []string {
	var next []string
	for _, n := range level {
		if n == db.meta.RootID {
			continue
		}
		for _, e := range db.edgeCache.Parents(n) {
			if e.IsTombstone() || e.Role() == data.EdgeRoleMirror ||
				e.Up == "root" || visited[e.Up] {
				continue
			}
			visited[e.Up] = true
			next = append(next, e.Up)
		}
	}
	sort.Strings(next)
	return next
}

// inheritedPolicy finds the nearest node above id with a policy for a type,
// or a default. It follows the edges that say where a node lives, so
// mirroring a node never changes what is stored, and it ends at this
// instance's root.
func (db *DbJetStream) inheritedPolicy(id, typ string) (*record.Settings, error) {
	visited := map[string]bool{id: true}
	for next := db.levelAbove([]string{id}, visited); len(next) > 0; next = db.levelAbove(next, visited) {
		var found *record.Settings
		from := ""
		for _, up := range next {
			pts, err := db.policyPoints(up)
			if err != nil {
				return nil, err
			}
			s := policyFor(pts, typ, typ)
			if s == nil {
				s = policyFor(pts, "0", typ)
			}
			switch {
			case s == nil:
			case found == nil:
				found, from = s, up
			default:
				db.rec.reportConflict(id, from, up)
			}
		}
		if found != nil {
			return found, nil
		}
	}

	return nil, nil
}

// reportConflict logs, once for a node, that two nodes at the same distance
// above it both have a policy
func (r *recorder) reportConflict(id, used, other string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conflicts[id] {
		return
	}
	r.conflicts[id] = true
	log.Printf("STORE: node %v inherits a recording policy from both %v and %v; "+
		"using %v, which has the lowest ID. Set a policy on the node to choose.",
		id, used, other, used)
}

// policyPoint finds a point that is not deleted
func policyPoint(pts data.Points, typ, key string) (data.Point, bool) {
	for _, p := range pts {
		if p.Type == typ && idOf(p).key == key {
			return p, p.Tombstone%2 == 0
		}
	}
	return data.Point{}, false
}

// policyFor returns the policy a node's points set under a key, which is a
// point type or "0" for the default, nil if they set none. The settings that
// go with it are the node's for typ, or else its defaults.
func policyFor(pts data.Points, key, typ string) *record.Settings {
	p, ok := policyPoint(pts, data.PointTypeRecordPolicy, key)
	if !ok {
		return nil
	}
	mode, ok := record.ParseMode(p.Txt())
	if !ok {
		return nil
	}

	setting := func(name string) float64 {
		for _, k := range []string{typ, "0"} {
			if p, ok := policyPoint(pts, name, k); ok {
				return p.Val()
			}
		}
		return 0
	}

	return &record.Settings{
		Mode: mode,
		Period: client.PointDuration(setting(data.PointTypeRecordPeriod),
			time.Second, recordPeriodDefault, time.Second),
		MinChange: setting(data.PointTypeRecordMinChange),
	}
}

// isRecordPoint reports whether a point type configures recording
func isRecordPoint(typ string) bool {
	switch typ {
	case data.PointTypeRecordPolicy, data.PointTypeRecordPeriod,
		data.PointTypeRecordMinChange, data.PointTypeFieldMode:
		return true
	}
	return false
}

// pointSettings returns the policy for a point, nil when it is stored
// without a filter. header is the sender's Siot-Record-Policy; a value this
// instance does not know counts as none given.
func (db *DbJetStream) pointSettings(id string, p data.Point, header string) *record.Settings {
	rule := db.recordRule(id, p.Type)

	switch {
	case rule.remote, p.Tombstone%2 == 1, isRecordPoint(p.Type):
		return nil
	case db.rec.now().Before(rule.fieldUntil):
		return nil
	case header == data.PointValueRecordAll:
		return nil
	case header == data.PointValueRecordNone:
		return &record.Settings{Mode: record.None}
	}

	return rule.settings(header == data.PointValueRecordSample)
}

// recordPoint writes a point as its policy says and merges it into the point
// cache. The caller has checked that it is newer than the current value, and
// holds the node's lock.
func (db *DbJetStream) recordPoint(ctx context.Context, id string, targets []string,
	p data.Point, header string) (stored bool, err error) {

	r := db.rec
	origin := db.meta.RootID
	pt := idOf(p)
	s := db.pointSettings(id, p, header)

	entry, exists := r.get(id, pt)
	if exists && (s == nil || *entry.settings != *s) &&
		header != data.PointValueRecordAll && header != data.PointValueRecordNone {
		// Either the policy changed, or this point is a setting among
		// samples, which leaves the filter as it is.
		sample := db.recordRule(id, p.Type).settings(entry.sample)
		if sample == nil || *sample != *entry.settings {
			if err := db.retire(ctx, id, targets, pt, entry, sample); err != nil {
				return false, err
			}
			exists = false
		}
	}

	if s != nil && s.Mode == record.None {
		db.mergeSkippedTip(id, p, origin)
		if exists {
			// the sample this one replaced can no longer be stored
			entry.held = false
			r.put(id, pt, entry)
		}
		return false, nil
	}

	now := r.now()

	if s == nil || !s.Filtered() {
		if err := db.publishPoint(ctx, id, targets, p); err != nil {
			return false, err
		}
		db.mergePointTip(id, p, origin)
		if exists {
			if p.Tombstone%2 == 1 {
				r.drop(id, pt)
			} else {
				entry.filter.Stored(p, now)
				entry.held = false
				r.put(id, pt, entry)
			}
		}
		return true, nil
	}

	if !exists {
		entry = recordEntry{}
	}
	entry.settings = s
	entry.sample = header == data.PointValueRecordSample

	if !entry.sample && !db.recordRule(id, p.Type).sample {
		// a setting is stored as it was written, not averaged
		entry.filter.Restart()
	}
	store := entry.filter.Add(*s, p, now)
	entry.held = len(store) == 0
	for _, sp := range store {
		if err := db.publishPoint(ctx, id, targets, sp); err != nil {
			return false, err
		}
	}
	if entry.held {
		db.mergeSkippedTip(id, p, origin)
	} else {
		db.mergePointTip(id, p, origin)
	}
	r.put(id, pt, entry)

	return !entry.held, nil
}

func (db *DbJetStream) publishPoint(ctx context.Context, id string, targets []string, p data.Point) error {
	pts := data.Points{p}
	encoded := pts.Encode()
	for _, b := range targets {
		subject := nodePointSubject(b, db.meta.RootID, id, p.Type, p.Key)
		if err := db.publish(ctx, subject, encoded); err != nil {
			return fmt.Errorf("error publishing point to %v: %v", subject, err)
		}
	}
	return nil
}

// storeHeld writes the sample held for a point, or the average it ends, if the
// sample still is the current value. The check that refuses a point no newer than the current value does
// not apply, since the held sample is that value. The caller holds the
// node's lock.
func (db *DbJetStream) storeHeld(ctx context.Context, id string, targets []string,
	pt pointID, f *record.Filter) error {

	p, ok := db.skippedTip(id, pt)
	if !ok {
		return nil
	}
	for _, b := range targets {
		if _, err := db.ensureOriginStream(b); err != nil {
			return err
		}
	}
	if err := db.publishPoint(ctx, id, targets, f.Average(p)); err != nil {
		return err
	}
	db.markTipStored(id, pt, p)
	return nil
}

// retire removes the filter of a point whose policy is now to, nil for none.
// A held sample is stored first unless nothing is to be stored any more.
func (db *DbJetStream) retire(ctx context.Context, id string, targets []string,
	pt pointID, entry recordEntry, to *record.Settings) error {

	if entry.held && (to == nil || to.Mode != record.None) {
		if err := db.storeHeld(ctx, id, targets, pt, &entry.filter); err != nil {
			return err
		}
	}
	db.rec.drop(id, pt)
	return nil
}

// recordSweep stores the held samples whose period has passed, and removes
// the filters that are no longer needed: those of deleted nodes, of points
// whose policy changed, and of points that went quiet. With all set, every
// held sample is stored, for a clean shutdown.
func (db *DbJetStream) recordSweep(now time.Time, all bool) {
	if !all {
		db.endFieldModes(now)
	}

	r := db.rec
	gen := db.recordGen()

	type item struct {
		id string
		pt pointID
	}
	var items []item

	r.mu.Lock()
	changed := r.sweptGen != gen
	for id, m := range r.entries {
		for pt, e := range m {
			if changed || (e.held && (all || e.filter.Due(*e.settings, now))) ||
				(!e.held && e.filter.Quiet(*e.settings, now)) {
				items = append(items, item{id, pt})
			}
		}
	}
	r.mu.Unlock()

	failed := 0
	var lastErr error
	for _, it := range items {
		if err := db.sweepPoint(it.id, it.pt, now, all); err != nil {
			failed++
			lastErr = err
		}
	}
	if failed > 0 {
		log.Printf("STORE: %v held samples could not be stored, trying again: %v",
			failed, lastErr)
		return
	}

	r.mu.Lock()
	r.sweptGen = gen
	r.mu.Unlock()
}

// endFieldModes turns field mode off on the nodes where its time has passed
func (db *DbJetStream) endFieldModes(now time.Time) {
	r := db.rec
	ended := map[string]fieldMode{}
	r.mu.Lock()
	for id, m := range r.fieldModes {
		if !now.Before(m.until) {
			ended[id] = m
		}
	}
	r.mu.Unlock()

	self := db.meta.RootID
	for id, m := range ended {
		if db.edgeCache.OwningBoundary(id, self) != self {
			// the instance that owns the node turns it off
			r.mu.Lock()
			delete(r.fieldModes, id)
			r.mu.Unlock()
			continue
		}

		p := data.NewPointFloat(data.PointTypeFieldMode, "0", 0)
		p.Origin = self
		p.Time = now
		if set := time.Unix(0, m.set); !p.Time.After(set) {
			// the clock that turned it on is ahead
			p.Time = set.Add(time.Millisecond)
		}
		// sent as a client would, so open pages and upstreams see it. The
		// entry goes when the point arrives.
		if err := client.SendNodePoint(db.nc, id, p, false); err != nil {
			log.Printf("STORE: error ending field mode of node %v, trying again: %v", id, err)
		}
	}
}

func (db *DbJetStream) sweepPoint(id string, pt pointID, now time.Time, all bool) error {
	r := db.rec
	lock := r.nodeLock(id)
	lock.Lock()
	defer lock.Unlock()

	// the entry may have changed since it was picked
	e, ok := r.get(id, pt)
	if !ok {
		return nil
	}

	ctx := context.Background()
	_, targets := db.targetBoundaries(id)

	s := db.recordRule(id, pt.typ).settings(e.sample)
	deleted := db.hasEdges(id) && !db.isUnder(id, db.meta.RootID)
	if deleted || s == nil || *s != *e.settings {
		return db.retire(ctx, id, targets, pt, e, s)
	}

	switch {
	case e.held && (all || e.filter.Due(*s, now)):
		p, held := db.skippedTip(id, pt)
		if err := db.storeHeld(ctx, id, targets, pt, &e.filter); err != nil {
			return err
		}
		e.held = false
		if held {
			e.filter.Stored(p, now)
		}
		// a point from another instance may have ended the hold, and
		// with it the filter, while the sample was being written
		if _, ok := r.get(id, pt); ok {
			r.put(id, pt, e)
		}
	case !e.held && e.filter.Quiet(*s, now):
		r.drop(id, pt)
	}

	return nil
}

// runRecorder stores held samples as their periods pass, until stop is
// closed
func (db *DbJetStream) runRecorder(stop chan struct{}) {
	ticker := time.NewTicker(recordSweepPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			db.recordSweep(db.rec.now(), false)
		case <-stop:
			return
		}
	}
}

// mergeSkippedTip makes a point that is not stored the current value
func (db *DbJetStream) mergeSkippedTip(id string, p data.Point, origin string) {
	db.mergeTip(id, p, origin, false)
}

// setTipStored keeps track of which current values are not stored. A value
// that takes the place of a held sample ends the hold. The caller holds
// pointMu.
func (db *DbJetStream) setTipStored(id string, pt pointID, origin string, stored bool) {
	m := db.skippedTips[id]
	if !stored {
		if m == nil {
			m = make(map[pointID]bool)
			db.skippedTips[id] = m
		}
		m[pt] = true
		return
	}

	delete(m, pt)
	if len(m) == 0 {
		delete(db.skippedTips, id)
	}

	if origin != db.meta.RootID {
		// what this instance last stored is no longer what a change is
		// measured from, so start again
		db.rec.drop(id, pt)
	}
}

// skippedTip returns a point's current value if it is not stored
func (db *DbJetStream) skippedTip(id string, pt pointID) (data.Point, bool) {
	db.pointMu.RLock()
	defer db.pointMu.RUnlock()

	if !db.skippedTips[id][pt] {
		return data.Point{}, false
	}
	for _, p := range db.pointCache[id] {
		if idOf(p) == pt {
			return p, true
		}
	}
	return data.Point{}, false
}

// markTipStored records that the current value of a point is now stored,
// unless another value has taken its place
func (db *DbJetStream) markTipStored(id string, pt pointID, stored data.Point) {
	db.pointMu.Lock()
	defer db.pointMu.Unlock()

	for _, p := range db.pointCache[id] {
		if idOf(p) == pt && p.Time.Equal(stored.Time) {
			db.setTipStored(id, pt, db.meta.RootID, true)
			return
		}
	}
}

// storedValues returns a node's current values for copying to another
// boundary. A value that is not stored must not become stored by the copy, so
// the last stored one takes its place, read from this instance's streams for
// the boundaries given. A point that was never stored is left out.
func (db *DbJetStream) storedValues(ctx context.Context, id string, from []string) (data.Points, error) {
	var ret data.Points

	for _, p := range db.cachedNodePoints(id) {
		if _, skipped := db.skippedTip(id, idOf(p)); !skipped {
			ret = append(ret, p)
			continue
		}

		for _, b := range from {
			history, err := db.js.Stream(ctx, streamName(b, db.meta.RootID))
			if errors.Is(err, jetstream.ErrStreamNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			msg, err := db.lastOwnMsg(ctx, history,
				nodePointSubject(b, db.meta.RootID, id, p.Type, p.Key))
			if err != nil {
				return nil, err
			}
			if msg == nil {
				continue
			}
			pts, err := data.DecodePoints(msg.Data)
			if err != nil {
				return nil, err
			}
			ret = append(ret, pts...)
			break
		}
	}

	return ret, nil
}
