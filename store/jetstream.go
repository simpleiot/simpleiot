package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

// Meta contains metadata about the store instance, persisted in the
// META KV bucket.
type Meta struct {
	RootID string `json:"rootID"`
	JWTKey []byte `json:"jwtKey"`
}

// JsConfig holds JetStream store tunables.
type JsConfig struct {
	// MaxMsgsPerSubject bounds per-subject history in the streams on
	// this instance; 0 uses the default (20000), -1 means unlimited.
	// Retention is per subject, so subject tips (current state) are
	// always preserved, including rarely-updated config points that
	// time- or size-based policies could silently drop. Changing the
	// value applies to each existing stream the first time it is
	// ensured or discovered after restart, and JetStream trims
	// existing subjects to the new limit.
	MaxMsgsPerSubject int64

	// Compression selects the file store compression algorithm: "" uses
	// the default (s2), "s2" is explicit, and "none" disables it. Point
	// streams compress unusually well -- the same point type repeats in
	// every message and keys come from a small set -- so this trades a
	// little CPU for a large part of the disk. Like MaxMsgsPerSubject,
	// the value applies to each stream the first time it is ensured or
	// discovered after restart.
	//
	// JetStream compresses a block when it seals it, not while it is the
	// active block being written, so a store that still fits inside its
	// first block is unchanged. Measured on scraped points: 20k messages
	// (one unsealed block) saved nothing, while 100k messages (three
	// sealed blocks and one active) went from 33.4 MB to 11.7 MB. The
	// sealed portion compresses to roughly a sixth; the active block is
	// what keeps the whole-store figure short of that.
	Compression string
}

// Store compression settings, as they are written on the command line
// and in the environment.
const (
	CompressionS2   = "s2"
	CompressionNone = "none"
)

// defaultMaxMsgsPerSubject bounds per-subject history when no retention
// is configured: about four months of 10-minute data or two weeks of
// per-minute data, effectively unlimited for rarely-written configuration
// subjects, and a bounded disk footprint on unattended devices.
//
// The default is deliberately generous now that streams are compressed.
// Four times the history costs well under twice the disk of the earlier
// uncompressed default, and history that has already wrapped cannot be
// recovered, so the cheaper mistake is keeping too much.
const defaultMaxMsgsPerSubject = 20000

// DbJetStream implements the store backend using NATS JetStream with
// boundary-origin streams (ADR-7): each (boundary, origin instance)
// pair gets one stream holding both node points and edge points for
// the nodes the boundary owns. Only the origin instance appends to a
// stream. Current state is the merge of subject tips across the
// streams for a boundary, held in the in-memory edge and point caches,
// which are fully populated at startup and are the read path.
type DbJetStream struct {
	js        jetstream.JetStream
	nc        *nats.Conn
	metaKV    jetstream.KeyValue
	meta      Meta
	cfg       JsConfig
	edgeCache *EdgeCache

	pointMu    sync.RWMutex
	pointCache map[string]data.Points // nodeID -> current point tips
	// pointOrigin tracks which instance wrote each tip
	// (nodeID -> "type|key" -> origin instance ID)
	pointOrigin map[string]map[string]string
	// localPoints holds the nodes with points stored in this instance's
	// own boundary, by this instance or its upstream. A downstream
	// instance cannot write there, so it is what ownedHere trusts.
	localPoints map[string]bool

	// streams caches handles for origin streams this instance has
	// ensured, so the ensure path hits the JetStream API once per
	// stream per process
	streamMu sync.Mutex
	streams  map[string]jetstream.Stream
	// states caches handles for state streams that exist and are seeded
	// (see state.go)
	states map[string]jetstream.Stream

	// held keeps replica stream messages that are not yet in their
	// boundary, by the node each waits on, then by subject (see
	// holdReplica)
	heldMu    sync.Mutex
	held      map[string]map[string]heldReplica
	heldCount int

	// startLoad is how long loading current values took at start-up
	startLoad time.Duration

	// health tracks failed writes; see WriteHealth
	health writeHealth

	// msgCap is the per-subject history in effect when it is below the
	// configured value, 0 otherwise. The trimmer lowers it when space
	// runs short, and the storeMsgsPerSubject root point sets it (see
	// trim.go).
	msgCap atomic.Int64
	// trimKick asks the trimmer for a pass now, after a write was refused
	// for lack of space
	trimKick chan struct{}
}

// streamName returns the stream name for a (boundary, origin) pair.
// Stream names cannot contain dots, so the subject separator becomes an
// underscore, the same substitution the NATS server makes when it derives
// a name from a subject. Node IDs may carry dashes of their own but never
// an underscore, so an underscore keeps the two IDs legible and separable.
func streamName(boundaryID, originID string) string {
	return "inst_" + boundaryID + "_" + originID
}

// streamCaptureSubject returns the subject space a boundary-origin
// stream captures. Subject spaces never overlap between streams
// because both routing tokens are in every subject.
func streamCaptureSubject(boundaryID, originID string) string {
	return fmt.Sprintf("inst.%v.%v.>", boundaryID, originID)
}

// streamBoundaryOrigin extracts the boundary and origin IDs from a
// stream's capture subject. ok is false for streams that are not
// boundary-origin streams (for example KV backing streams).
func streamBoundaryOrigin(cfg jetstream.StreamConfig) (boundary, origin string, ok bool) {
	if len(cfg.Subjects) != 1 {
		return "", "", false
	}
	tok := strings.Split(cfg.Subjects[0], ".")
	if len(tok) != 4 || tok[0] != "inst" || tok[3] != ">" {
		return "", "", false
	}
	return tok[1], tok[2], true
}

// nodePointSubject returns the storage subject for a node point.
func nodePointSubject(boundaryID, originID, nodeID, typ, key string) string {
	if key == "" {
		key = "0"
	}
	return fmt.Sprintf("inst.%v.%v.%v.p.%v.%v", boundaryID, originID, nodeID, typ, key)
}

// edgePointSubject returns the storage subject for edge points. Edges
// are stored with the parent node's boundary.
func edgePointSubject(boundaryID, originID, parentID, childID string) string {
	return fmt.Sprintf("inst.%v.%v.%v.ep.%v", boundaryID, originID, parentID, childID)
}

// NewJetStreamDb creates a new JetStream-backed store.
func NewJetStreamDb(nc *nats.Conn, rootID string, cfg JsConfig) (*DbJetStream, error) {
	if rootID != "" {
		if err := data.ValidID(rootID); err != nil {
			return nil, fmt.Errorf("instance ID: %w", err)
		}
	}

	// Wait for NATS connection to be established (server may not be up yet)
	timeout := time.After(10 * time.Second)
	for !nc.IsConnected() {
		select {
		case <-timeout:
			return nil, fmt.Errorf("timeout waiting for NATS connection")
		case <-time.After(50 * time.Millisecond):
		}
	}

	js, err := jetstream.New(nc)
	if err != nil {
		return nil, fmt.Errorf("error creating JetStream context: %v", err)
	}

	ctx := context.Background()

	// Create or get META KV bucket
	metaKV, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{
		Bucket: "META",
	})
	if err != nil {
		return nil, fmt.Errorf("error creating META KV bucket: %v", err)
	}

	db := &DbJetStream{
		js:          js,
		nc:          nc,
		metaKV:      metaKV,
		cfg:         cfg,
		edgeCache:   NewEdgeCache(),
		pointCache:  make(map[string]data.Points),
		pointOrigin: make(map[string]map[string]string),
		localPoints: make(map[string]bool),
		streams:     make(map[string]jetstream.Stream),
		states:      make(map[string]jetstream.Stream),
		held:        make(map[string]map[string]heldReplica),
		trimKick:    make(chan struct{}, 1),
	}

	log.Println("STORE: retention:", db.retentionDescription())
	log.Println("STORE: compression:", db.compressionDescription())

	// Load meta from KV
	err = db.loadMeta()
	if err != nil {
		return nil, fmt.Errorf("error loading meta: %v", err)
	}

	// Mandatory cache pre-population: read every boundary-origin
	// stream's subject tips into the edge and point caches before
	// serving anything, so the caches are the read path and a partial
	// entry can never be trusted
	loadStart := time.Now()
	streams, subjects, err := db.loadAllStreams()
	if err != nil {
		return nil, fmt.Errorf("error loading streams: %v", err)
	}
	db.startLoad = time.Since(loadStart)
	log.Printf("STORE: loaded current values in %v: %v streams, %v subjects",
		db.startLoad.Round(time.Millisecond), streams, subjects)

	if db.meta.RootID == "" {
		db.meta.RootID, err = db.initRoot(rootID)
		if err != nil {
			return nil, fmt.Errorf("error initializing root node: %v", err)
		}
	}

	// before any stream is created or updated, so streams keep a cap
	// lowered before a restart
	db.initMsgCap()

	if len(db.meta.JWTKey) == 0 {
		err = db.initJwtKey()
		if err != nil {
			return nil, fmt.Errorf("error initializing JWT key: %v", err)
		}
	}

	var devices []string
	for _, e := range db.edgeCache.AllByType(data.NodeTypeDevice) {
		if !e.IsTombstone() {
			devices = append(devices, e.Down)
		}
	}
	err = db.ensureDeviceStreams(devices)
	if err != nil {
		return nil, err
	}

	return db, nil
}

// ensureDeviceStreams creates this instance's origin stream for each
// device boundary, inst_<device>_<root>. A device pulls that stream by
// name when it syncs, so it has to exist before anything is written to
// it.
func (db *DbJetStream) ensureDeviceStreams(deviceIDs []string) error {
	for _, id := range deviceIDs {
		if id == db.meta.RootID {
			continue
		}
		_, err := db.ensureOriginStream(id)
		if err != nil {
			return fmt.Errorf("error creating stream for device %v: %v", id, err)
		}
	}
	return nil
}

func (db *DbJetStream) loadMeta() error {
	ctx := context.Background()

	entry, err := db.metaKV.Get(ctx, "rootID")
	if err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	if err == nil {
		db.meta.RootID = string(entry.Value())
	}

	entry, err = db.metaKV.Get(ctx, "jwtKey")
	if err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return err
	}
	if err == nil {
		db.meta.JWTKey = entry.Value()
	}

	return nil
}

func (db *DbJetStream) initJwtKey() error {
	// 32 bytes, the size of the HMAC-SHA256 output the tokens are
	// signed with
	db.meta.JWTKey = make([]byte, 32)
	_, err := rand.Read(db.meta.JWTKey)
	if err != nil {
		return fmt.Errorf("error generating JWT key: %v", err)
	}

	ctx := context.Background()
	_, err = db.metaKV.Put(ctx, "jwtKey", db.meta.JWTKey)
	if err != nil {
		return fmt.Errorf("error storing JWT key: %v", err)
	}

	return nil
}

// ensureOriginStream creates (or updates) this instance's origin stream
// for a boundary. Local writes only ever go through origin streams;
// Stage 3 adds a separate path for replica streams sourced from remote
// origins, which are never published to directly.
func (db *DbJetStream) ensureOriginStream(boundaryID string) (jetstream.Stream, error) {
	return db.ensureOriginStreamFor(boundaryID, db.meta.RootID)
}

func (db *DbJetStream) ensureOriginStreamFor(boundaryID, originID string) (jetstream.Stream, error) {
	name := streamName(boundaryID, originID)

	db.streamMu.Lock()
	s, ok := db.streams[name]
	db.streamMu.Unlock()
	if ok {
		return s, nil
	}

	ctx := context.Background()
	s, err := db.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:              name,
		Subjects:          []string{streamCaptureSubject(boundaryID, originID)},
		MaxMsgsPerSubject: db.maxMsgsForStream(name),
		Compression:       db.compressionForStream(name),
	})
	if err != nil {
		return nil, fmt.Errorf("error creating stream %v: %v", name, err)
	}

	if _, err := db.ensureStateStream(ctx, s); err != nil {
		return nil, err
	}

	db.streamMu.Lock()
	db.streams[name] = s
	db.streamMu.Unlock()

	return s, nil
}

// retentionDescription describes the effective retention policy for the log
// written at startup.
//
// The policy is resolved from a flag, an environment variable, and a default,
// and none of those is otherwise visible once the instance is running. A
// value set through the environment is the least visible of the three, since
// it does not appear on the command line the operator typed.
func (db *DbJetStream) retentionDescription() string {
	switch {
	case db.cfg.MaxMsgsPerSubject > 0:
		return fmt.Sprintf(
			"%v points per subject; current state is always preserved",
			db.cfg.MaxMsgsPerSubject)

	case db.cfg.MaxMsgsPerSubject < 0:
		return "unlimited points per subject"
	}

	return fmt.Sprintf(
		"%v points per subject (default); current state is always preserved",
		defaultMaxMsgsPerSubject)
}

// compressionForStream resolves the file store compression for a stream.
// Compression is on unless it is explicitly turned off, since point streams
// compress to roughly a fifth of their size and the CPU cost is far below
// what any SIOT write rate produces.
//
// An unrecognized setting falls back to the default rather than failing to
// start, and is reported by the startup log.
func (db *DbJetStream) compressionForStream(_ string) jetstream.StoreCompression {
	if db.cfg.Compression == CompressionNone {
		return jetstream.NoCompression
	}

	return jetstream.S2Compression
}

// compressionDescription describes the effective compression for the log
// written at startup, naming a setting that could not be understood.
func (db *DbJetStream) compressionDescription() string {
	switch db.cfg.Compression {
	case "":
		return "s2 (default)"
	case CompressionS2, CompressionNone:
		return db.cfg.Compression
	}

	return fmt.Sprintf("s2 (default; %q is not a compression setting)",
		db.cfg.Compression)
}

// maxMsgsForStream resolves the per-subject retention limit for a
// stream by name. Every stream gets the same limit, so history is the
// same depth everywhere: the configured value, or the lower cap the
// trimmer or the storeMsgsPerSubject point has set.
func (db *DbJetStream) maxMsgsForStream(_ string) int64 {
	configured := db.configuredMaxMsgs()
	if c := db.msgCap.Load(); c > 0 && (configured == 0 || c < configured) {
		return c
	}
	return configured
}

// configuredMaxMsgs resolves the configured per-subject limit; 0 means
// unlimited.
func (db *DbJetStream) configuredMaxMsgs() int64 {
	switch {
	case db.cfg.MaxMsgsPerSubject > 0:
		return db.cfg.MaxMsgsPerSubject
	case db.cfg.MaxMsgsPerSubject < 0:
		// explicitly unlimited
		return 0
	}
	return defaultMaxMsgsPerSubject
}

// mergePointTip merges a single point into the point cache, applying
// the ADR-7 tip merge rule. It returns true if the point became the
// current tip.
func (db *DbJetStream) mergePointTip(nodeID string, pIn data.Point, origin string) bool {
	if pIn.Key == "" {
		pIn.Key = "0"
	}
	k := pIn.Type + "|" + pIn.Key

	db.pointMu.Lock()
	defer db.pointMu.Unlock()

	origins := db.pointOrigin[nodeID]
	if origins == nil {
		origins = make(map[string]string)
		db.pointOrigin[nodeID] = origins
	}

	pts := db.pointCache[nodeID]
	for i, p := range pts {
		if p.Type == pIn.Type && p.Key == pIn.Key {
			if !tipWins(p.Time, origins[k], pIn.Time, origin) {
				return false
			}
			// copy-on-write so slices handed out by getNodes are not
			// mutated underneath readers
			npts := append(data.Points{}, pts...)
			npts[i] = pIn
			db.pointCache[nodeID] = npts
			origins[k] = origin
			return true
		}
	}

	db.pointCache[nodeID] = append(pts, pIn)
	origins[k] = origin
	return true
}

// pointIsTip reports whether the point would become the current tip if
// written now.
func (db *DbJetStream) pointIsTip(nodeID string, pIn data.Point, origin string) bool {
	if pIn.Key == "" {
		pIn.Key = "0"
	}
	k := pIn.Type + "|" + pIn.Key

	db.pointMu.RLock()
	defer db.pointMu.RUnlock()

	for _, p := range db.pointCache[nodeID] {
		if p.Type == pIn.Type && p.Key == pIn.Key {
			return tipWins(p.Time, db.pointOrigin[nodeID][k], pIn.Time, origin)
		}
	}
	return true
}

// targetBoundaries returns every boundary this instance stores a node's
// subjects under: the owning boundary, where the node lives, and each
// device boundary in the delivery set, which receives a copy of what this
// instance writes. The owner comes first.
func (db *DbJetStream) targetBoundaries(id string) (owner string, targets []string) {
	origin := db.meta.RootID
	owner = db.edgeCache.OwningBoundary(id, origin)
	targets = []string{owner}
	for _, b := range db.edgeCache.DeliveryBoundaries(id, origin) {
		if b != owner {
			targets = append(targets, b)
		}
	}
	return owner, targets
}

// nodePoints writes node points to this instance's origin stream for
// the node's owning boundary, copies them into the stream for each other
// device in the node's delivery set, and updates the point cache.
func (db *DbJetStream) nodePoints(id string, points data.Points) error {
	points.Collapse()

	origin := db.meta.RootID
	boundary, targets := db.targetBoundaries(id)

	// backstop for the startup pre-population: on a cache miss, load
	// the node's current points from JetStream before adding new ones,
	// so the cache can never be seeded from a partial write
	err := db.ensureNodePointsCached(boundary, id)
	if err != nil {
		return err
	}

	for _, b := range targets {
		_, err = db.ensureOriginStream(b)
		if err != nil {
			return err
		}
	}

	ctx := context.Background()

	for _, pIn := range points {
		if pIn.Time.IsZero() {
			pIn.Time = time.Now()
		}
		if pIn.Key == "" {
			pIn.Key = "0"
		}

		if !db.pointIsTip(id, pIn, origin) {
			log.Println("Ignoring node point due to timestamps:", id, pIn)
			continue
		}

		pts := data.Points{pIn}
		encoded := pts.Encode()
		for _, b := range targets {
			subject := nodePointSubject(b, origin, id, pIn.Type, pIn.Key)
			err = db.publish(ctx, subject, encoded)
			if err != nil {
				return fmt.Errorf("error publishing point to %v: %v", subject, err)
			}
		}

		db.mergePointTip(id, pIn, origin)
	}

	if boundary == origin {
		db.markLocalPoints(id)
	}

	return nil
}

// edgePoints writes edge points to JetStream and updates the edge
// cache. Edges are stored with the parent node's boundary and copied
// into the stream for each other device in the parent's delivery set, so
// a node's subtree reaches every device the node does.
func (db *DbJetStream) edgePoints(nodeID, parentID string, points data.Points) error {
	// an unkeyed point is "" from a writer and "0" in the store; spell it
	// one way before any comparison, or a stored point and the incoming
	// point that replaces it look different and the edge keeps both
	points = append(data.Points{}, points...)
	for i := range points {
		if points[i].Key == "" {
			points[i].Key = "0"
		}
	}
	points.Collapse()

	if nodeID == parentID {
		return fmt.Errorf("error: edgePoints nodeID=parentID=%v", nodeID)
	}

	if nodeID == db.meta.RootID {
		for _, p := range points {
			if p.Type == data.PointTypeTombstone && p.Val() > 0 {
				return fmt.Errorf("error, can't delete root node")
			}
		}
	}

	if parentID == "" {
		parentID = "root"
	}

	// A live edge whose parent already sits at or below the child would
	// close a loop through the tree, and every walk of the tree (scope
	// checks, upstream fan-out, the UI's expand) would then run until it
	// gave up. The check is here, at the one place every edge is written,
	// so no caller can make one. Deleting an edge is always allowed, since
	// that is how a loop that arrived some other way is taken apart.
	if !edgeDeleted(points) && db.isUnder(parentID, nodeID) {
		return fmt.Errorf("error: edge %v -> %v would make a cycle", parentID, nodeID)
	}

	origin := db.meta.RootID
	var boundary string
	var targets []string
	if parentID == "root" {
		// an instance root edge always lives in the root node's own
		// boundary-origin stream, so a fresh instance starts with the
		// single stream inst_<rootID>_<rootID>
		boundary = nodeID
		origin = nodeID
		targets = []string{boundary}
	} else {
		boundary, targets = db.targetBoundaries(parentID)
	}

	// capture where the child's subjects are stored before this edge
	// lands, so a change in its owner or its delivery set can be acted on
	// afterward
	_, oldChildTargets := db.targetBoundaries(nodeID)

	s, err := db.ensureOriginStreamFor(boundary, origin)
	if err != nil {
		return err
	}
	for _, b := range targets[1:] {
		_, err = db.ensureOriginStreamFor(b, origin)
		if err != nil {
			return err
		}
	}

	ctx := context.Background()
	subject := edgePointSubject(boundary, origin, parentID, nodeID)

	// Extract nodeType from points (kept in persisted edge points
	// so it can be recovered on restart)
	var nodeType string
	var edgePoints data.Points
	for _, p := range points {
		if p.Type == data.PointTypeNodeType {
			nodeType = p.Txt()
		}
		edgePoints = append(edgePoints, p)
	}

	// Load existing edge points from this instance's own stream tip
	var dbPoints data.Points
	existing, err := db.lastOwnMsg(ctx, s, subject)
	if err != nil {
		return fmt.Errorf("error getting last edge msg for %v: %v", subject, err)
	}
	if existing != nil {
		dbPoints, _ = data.DecodePoints(existing.Data)
		// an edge written before keys were spelled one way can hold
		// several points of a type; keep the newest of each
		dbPoints.Collapse()
	}

	// Merge: newer timestamps win
	var writePoints data.Points
	for _, pIn := range edgePoints {
		if pIn.Time.IsZero() {
			pIn.Time = time.Now()
		}

		found := false
		for _, pDb := range dbPoints {
			if pIn.Type == pDb.Type && pIn.Key == pDb.Key {
				found = true
				if pDb.Time.Before(pIn.Time) || pDb.Time.Equal(pIn.Time) {
					writePoints = append(writePoints, pIn)
				} else {
					log.Println("Ignoring edge point due to timestamps:", nodeID, pIn)
					writePoints = append(writePoints, pDb)
				}
				break
			}
		}
		if !found {
			writePoints = append(writePoints, pIn)
		}
	}

	// Keep existing points that weren't in the incoming set
	for _, pDb := range dbPoints {
		found := false
		for _, pIn := range edgePoints {
			if pIn.Type == pDb.Type && pIn.Key == pDb.Key {
				found = true
				break
			}
		}
		if !found {
			writePoints = append(writePoints, pDb)
		}
	}

	// a new edge must carry a nodeType point; check before publishing so
	// the stream and edge cache cannot diverge
	entry, ok := db.edgeCache.Get(parentID, nodeID)
	if !ok && nodeType == "" {
		return fmt.Errorf("node type must be sent with new edges")
	}

	// a new edge or a tombstone transition can change the child's
	// owning boundary (a move lands as new-edge-then-tombstone, an
	// undelete restores a path); note it now, act after the cache
	// reflects the write
	wasTombstone := ok && entry.IsTombstone()
	newTombstone, _ := writePoints.ValueBool(data.PointTypeTombstone, "")
	boundaryCheck := !ok || wasTombstone != newTombstone

	// Publish merged edge points
	encoded := writePoints.Encode()
	for _, b := range targets {
		subject := edgePointSubject(b, origin, parentID, nodeID)
		err = db.publish(ctx, subject, encoded)
		if err != nil {
			return fmt.Errorf("error publishing edge points to %v: %v", subject, err)
		}
	}

	if !ok && parentID == "root" && nodeID != db.meta.RootID {
		log.Println("inserting new root node, update root in meta")
		_, err = db.metaKV.Put(ctx, "rootID", []byte(nodeID))
		if err != nil {
			return fmt.Errorf("error updating root id in meta: %v", err)
		}
		db.meta.RootID = nodeID
	}

	db.edgeCache.MergeEdgePoints(parentID, nodeID, nodeType, origin, writePoints)
	db.releaseReplica(nodeID)

	// a device joining the tree gets the stream this instance writes its
	// configuration to now, so the device can pull it by name from its
	// first connection
	if !ok && !newTombstone && nodeType == data.NodeTypeDevice {
		err = db.ensureDeviceStreams([]string{nodeID})
		if err != nil {
			return err
		}
	}

	// a fully deleted node keeps its subjects where they are; an
	// undelete migrates them if ownership or delivery moved in the
	// meantime
	if boundaryCheck && len(db.edgeCache.UpIDs(nodeID, false)) > 0 {
		_, newChildTargets := db.targetBoundaries(nodeID)
		added := boundaryDiff(newChildTargets, oldChildTargets)
		removed := boundaryDiff(oldChildTargets, newChildTargets)
		if len(added) > 0 || len(removed) > 0 {
			err := db.migrateBoundary(nodeID, added, removed, make(map[string]bool))
			if err != nil {
				log.Printf("STORE: error migrating %v (added %v, removed %v): %v",
					nodeID, added, removed, err)
			}
		}
	}

	return nil
}

// boundaryCommon returns the boundaries in a that are also in b.
func boundaryCommon(a, b []string) []string {
	return boundaryDiff(a, boundaryDiff(a, b))
}

// boundaryDiff returns the boundaries in a that are not in b.
func boundaryDiff(a, b []string) []string {
	var out []string
	for _, x := range a {
		found := false
		for _, y := range b {
			if x == y {
				found = true
				break
			}
		}
		if !found {
			out = append(out, x)
		}
	}
	return out
}

// migrateBoundary handles a node whose set of storage boundaries changed,
// because its owner moved or a device was added to or removed from its
// delivery set. added and removed are the boundaries that came and went
// for the node whose edge was written; a descendant gained or lost a
// subset of the same ones, so the node's own targets decide which apply.
//
// For each added boundary the node still targets, its current subject
// tips and child edges are republished into that boundary's origin
// stream, preserving original point timestamps. For each removed
// boundary it no longer targets, its subjects are purged there. The walk
// then continues into owned descendants. Descendants that are boundaries
// themselves own their subtree and do not move; tombstoned paths are left
// in place (an undelete migrates them when it restores ownership).
func (db *DbJetStream) migrateBoundary(nodeID string, added, removed []string,
	visited map[string]bool) error {

	if visited[nodeID] {
		return nil
	}
	visited[nodeID] = true

	origin := db.meta.RootID
	_, targets := db.targetBoundaries(nodeID)

	seed := boundaryCommon(added, targets)
	purge := boundaryDiff(removed, targets)

	db.pointMu.RLock()
	pts := append(data.Points{}, db.pointCache[nodeID]...)
	db.pointMu.RUnlock()

	children := db.edgeCache.Children(nodeID)

	// a freshly created node has nothing to move
	if len(pts) > 0 || len(children) > 0 {
		ctx := context.Background()

		// republish before purging so there is never a window with no
		// stored copy
		for _, b := range seed {
			_, err := db.ensureOriginStream(b)
			if err != nil {
				return err
			}

			for _, p := range pts {
				subject := nodePointSubject(b, origin, nodeID, p.Type, p.Key)
				one := data.Points{p}
				err := db.publish(ctx, subject, one.Encode())
				if err != nil {
					return fmt.Errorf("error republishing %v: %v", subject, err)
				}
			}

			// child edges belong to this node's boundaries, tombstoned
			// or not
			for _, e := range children {
				subject := edgePointSubject(b, origin, nodeID, e.Down)
				err := db.publish(ctx, subject, e.Points.Encode())
				if err != nil {
					return fmt.Errorf("error republishing %v: %v", subject, err)
				}
			}
		}

		err := db.purgeNodeSubjects(nodeID, purge)
		if err != nil {
			return err
		}
	}

	for _, e := range children {
		if e.IsTombstone() {
			continue
		}
		if db.edgeCache.IsBoundary(e.Down, origin) {
			continue
		}
		err := db.migrateBoundary(e.Down, added, removed, visited)
		if err != nil {
			return err
		}
	}

	return nil
}

// purgeNodeSubjects removes a node's subjects (its points and its child
// edges) from this instance's origin stream for each boundary listed, and
// from that stream's state stream: NATS copies messages to a state stream,
// not purges. The history goes first, so a stop in between leaves current
// values that the next purge still finds.
func (db *DbJetStream) purgeNodeSubjects(nodeID string, boundaries []string) error {
	ctx := context.Background()
	self := db.meta.RootID

	for _, b := range boundaries {
		filter := fmt.Sprintf("inst.%v.%v.%v.>", b, self, nodeID)

		for _, p := range []struct{ name, filter string }{
			{streamName(b, self), filter},
			{client.StateStreamName(b, self), client.StateSubject(filter)},
		} {
			s, err := db.js.Stream(ctx, p.name)
			if errors.Is(err, jetstream.ErrStreamNotFound) {
				continue
			}
			if err != nil {
				return fmt.Errorf("error getting stream %v: %v", p.name, err)
			}

			err = s.Purge(ctx, jetstream.WithPurgeSubject(p.filter))
			if err != nil {
				return fmt.Errorf("error purging %v: %v", p.filter, err)
			}
		}
	}

	return nil
}

// lastOwnMsg returns the newest message this instance stored on a subject,
// nil if there is none. The history stream has it as soon as it is written.
// A subject whose history has aged out is read from the state stream, which
// keeps the newest message of every subject.
func (db *DbJetStream) lastOwnMsg(ctx context.Context, history jetstream.Stream,
	subject string) (*jetstream.RawStreamMsg, error) {

	msg, err := history.GetLastMsgForSubject(ctx, subject)
	if err == nil {
		return msg, nil
	}
	if !errors.Is(err, jetstream.ErrMsgNotFound) {
		return nil, err
	}

	state, err := db.ensureStateStream(ctx, history)
	if err != nil {
		return nil, err
	}
	msg, err = state.GetLastMsgForSubject(ctx, client.StateSubject(subject))
	if errors.Is(err, jetstream.ErrMsgNotFound) {
		return nil, nil
	}
	return msg, err
}

// loadAllStreams loads the current values of every boundary-origin stream
// into the caches, and returns how many streams and subjects it read.
func (db *DbJetStream) loadAllStreams() (streams, subjects int, err error) {
	ctx := context.Background()

	load := func(cfg jetstream.StreamConfig) {
		n, err := db.loadStream(cfg)
		if err != nil {
			log.Printf("STORE: error loading stream %v: %v", cfg.Name, err)
			return
		}
		streams++
		subjects += n
	}

	// streams this instance trusts load first, so the tree a downstream
	// instance's writes are checked against (see replicaWait) is in place
	// before them
	var replicas []jetstream.StreamConfig

	lister := db.js.ListStreams(ctx, jetstream.WithStreamListSubject("inst.>"))
	for si := range lister.Info() {
		boundary, origin, ok := streamBoundaryOrigin(si.Config)
		if ok && origin != db.meta.RootID && boundary != db.meta.RootID {
			replicas = append(replicas, si.Config)
			continue
		}
		load(si.Config)
	}
	if err := lister.Err(); err != nil {
		return streams, subjects, err
	}

	for _, cfg := range replicas {
		load(cfg)
	}

	return streams, subjects, nil
}

// loadStream merges one stream's current values into the edge and point
// caches, and returns how many subjects it read. The values come from the
// stream's state stream, then from any history NATS has not copied there
// yet. It is safe to call concurrently with live writes and more than once
// per stream (the tip merge is idempotent).
func (db *DbJetStream) loadStream(cfg jetstream.StreamConfig) (subjects int, err error) {
	_, origin, ok := streamBoundaryOrigin(cfg)
	if !ok {
		// not a boundary-origin stream (e.g. a KV backing stream)
		return 0, nil
	}

	ctx := context.Background()
	history, err := db.js.Stream(ctx, cfg.Name)
	if err != nil {
		return 0, err
	}

	state, err := db.ensureStateStream(ctx, history)
	if err != nil {
		return 0, err
	}

	merge := func(subject string, payload []byte) {
		db.mergeStoredMsg(subject, payload, origin, false)
	}

	subjects, next, err := db.readState(ctx, state, merge)
	if err != nil {
		return subjects, err
	}

	_, err = db.readHistoryTail(ctx, history, next, merge)

	return subjects, err
}

// mergeStoredMsg merges one stored message into the caches, and reports
// whether it changed a current value. subject is the storage subject:
// inst.<boundary>.<origin>.<nodeID>.p.<type>.<key> for node points or
// inst.<boundary>.<origin>.<parentID>.ep.<childID> for edge points.
func (db *DbJetStream) mergeStoredMsg(subject string, payload []byte, origin string, live bool) bool {
	if origin != db.meta.RootID {
		// a replica's messages are checked against its boundary. They
		// come in no particular order, so one whose node has not been
		// placed yet is held until it is.
		return db.mergeReplicaMsg(subject, payload, origin, live)
	}

	tok := strings.Split(subject, ".")

	pts, err := data.DecodePoints(payload)
	if err != nil {
		log.Printf("error decoding points from %v: %v", subject, err)
		return false
	}

	switch {
	case len(tok) == 7 && tok[4] == "p":
		if tok[1] == db.meta.RootID {
			db.markLocalPoints(tok[3])
		}

		changed := false
		for _, p := range pts {
			if p.Type == "" {
				p.Type = tok[5]
			}
			if p.Key == "" {
				p.Key = tok[6]
			}
			if db.mergePointTip(tok[3], p, origin) {
				changed = true
			}
		}
		return changed

	case len(tok) == 6 && tok[4] == "ep":
		parentID, childID := tok[3], tok[5]

		nodeType := ""
		for _, p := range pts {
			if p.Type == data.PointTypeNodeType {
				nodeType = p.Txt()
				break
			}
		}

		changed := db.edgeCache.MergeEdgePoints(parentID, childID, nodeType, origin, pts)
		db.releaseReplica(childID)
		return changed
	}

	return false
}

// loadPointSubjects merges the message of each node point subject matching
// filter in a state stream into the point cache, and returns how many
// subjects it read.
func (db *DbJetStream) loadPointSubjects(s jetstream.Stream, origin, filter string) int {
	ctx := context.Background()

	info, err := s.Info(ctx, jetstream.WithSubjectFilter(filter))
	if err != nil {
		log.Printf("error getting stream info for %v: %v", filter, err)
		return 0
	}

	for subject := range info.State.Subjects {
		msg, err := s.GetLastMsgForSubject(ctx, subject)
		if err != nil {
			log.Printf("error getting last msg for %v: %v", subject, err)
			continue
		}

		db.mergeStoredMsg(client.StorageSubject(subject), msg.Data, origin, false)
	}

	return len(info.State.Subjects)
}

// loadNodePoints merges one node's current points, read from the state
// streams of its owning boundary, into the point cache.
func (db *DbJetStream) loadNodePoints(boundary, nodeID string) error {
	ctx := context.Background()

	lister := db.js.ListStreams(ctx,
		jetstream.WithStreamListSubject(fmt.Sprintf("inst.%v.>", boundary)))

	for si := range lister.Info() {
		b, o, ok := streamBoundaryOrigin(si.Config)
		if !ok {
			continue
		}

		history, err := db.js.Stream(ctx, si.Config.Name)
		if err != nil {
			log.Printf("error getting stream %v: %v", si.Config.Name, err)
			continue
		}
		state, err := db.ensureStateStream(ctx, history)
		if err != nil {
			log.Printf("error getting state stream of %v: %v", si.Config.Name, err)
			continue
		}

		db.loadPointSubjects(state, o, fmt.Sprintf("state.%v.%v.%v.p.>", b, o, nodeID))
	}

	return lister.Err()
}

// cachedNodePoints returns a copy of a node's points from the point
// cache, empty if the node has none cached.
func (db *DbJetStream) cachedNodePoints(id string) data.Points {
	db.pointMu.RLock()
	defer db.pointMu.RUnlock()
	return append(data.Points{}, db.pointCache[id]...)
}

// ensureNodePointsCached makes sure the point cache holds an entry for
// the node, loading current points from JetStream on a miss. After
// this returns, an empty entry means the node has no points.
func (db *DbJetStream) ensureNodePointsCached(boundary, id string) error {
	db.pointMu.RLock()
	_, ok := db.pointCache[id]
	db.pointMu.RUnlock()
	if ok {
		return nil
	}

	err := db.loadNodePoints(boundary, id)
	if err != nil {
		return err
	}

	db.pointMu.Lock()
	if _, ok := db.pointCache[id]; !ok {
		db.pointCache[id] = data.Points{}
	}
	db.pointMu.Unlock()

	return nil
}

// getNodes retrieves nodes based on parent/id/type filters.
// If parent is "all", all instances of node id are returned.
// If parent is set and id is "all", all children are returned.
// If parent is "root" and id is "all", the root node is returned.
func (db *DbJetStream) getNodes(_ any, parent, id, typ string, includeDel bool) ([]data.NodeEdge, error) {
	if parent == "" || parent == "none" {
		return nil, errors.New("parent must be set to valid ID, or all")
	}

	if id == "" {
		id = "all"
	}

	var edges []EdgeEntry

	switch {
	case parent == "root":
		// an instance has exactly one root, the one recorded in meta.
		// Selecting it by ID rather than taking whatever sits under the
		// virtual "root" parent keeps a stray edge -- a replica's root
		// anchor loaded by an older version, say -- from standing in as
		// this instance's root
		want := db.meta.RootID
		if id != "all" && id != want {
			want = ""
		}
		for _, e := range db.edgeCache.Children("root") {
			if e.Down == want {
				edges = append(edges, e)
			}
		}
	case parent == "all" && id == "all":
		// every edge for a node type, which is how the authorizer finds
		// the credentials in a tree without walking it
		if typ == "" {
			return nil, errors.New("parent and id of all requires a node type")
		}
		edges = db.edgeCache.AllByType(typ)
	case parent == "all":
		edges = db.edgeCache.Parents(id)
	case id == "all":
		edges = db.edgeCache.Children(parent)
	default:
		e, ok := db.edgeCache.Get(parent, id)
		if ok {
			edges = []EdgeEntry{e}
		}
	}

	if typ != "" {
		var filtered []EdgeEntry
		for _, e := range edges {
			if e.Type == typ {
				filtered = append(filtered, e)
			}
		}
		edges = filtered
	}

	var ret []data.NodeEdge
	for _, edge := range edges {
		ne := data.NodeEdge{
			ID:         edge.Down,
			Parent:     edge.Up,
			Type:       edge.Type,
			EdgePoints: edge.Points,
		}

		if !includeDel {
			tombstone, _ := ne.IsTombstone()
			if tombstone {
				continue
			}
		}

		// The cache is the read path; a miss means the node has not
		// been seen since startup, so load it once as a backstop
		db.pointMu.RLock()
		points, ok := db.pointCache[edge.Down]
		db.pointMu.RUnlock()
		if !ok {
			boundary := db.edgeCache.OwningBoundary(edge.Down, db.meta.RootID)
			err := db.ensureNodePointsCached(boundary, edge.Down)
			if err != nil {
				log.Printf("error loading node points for %v: %v", edge.Down, err)
			}
			db.pointMu.RLock()
			points = db.pointCache[edge.Down]
			db.pointMu.RUnlock()
		}
		ne.Points = append(data.Points{}, points...)

		ret = append(ret, ne)
	}

	return ret, nil
}

// up returns upstream node IDs for a given node.
func (db *DbJetStream) up(id string, includeDeleted bool) ([]string, error) {
	return db.edgeCache.UpIDs(id, includeDeleted), nil
}

// userCheck checks user authentication.
func (db *DbJetStream) userCheck(email, password string) (data.Nodes, error) {
	// Find all user-type edges
	userEdges := db.edgeCache.AllByType(data.NodeTypeUser)

	var users []data.NodeEdge
	checked := false

	for _, edge := range userEdges {
		// a user under a device signs in on that device, not here: a
		// default account on any device would otherwise be a default
		// account on the upstream
		if !db.userIsLocal(edge.Down) {
			continue
		}

		ne, err := db.getNodes(nil, "all", edge.Down, "", false)
		if err != nil {
			log.Println("Error getting user node for id:", edge.Down)
			continue
		}
		if len(ne) < 1 {
			continue
		}

		n := ne[0].ToNode()
		u := n.ToUser()
		if u.Email == email {
			checked = true
			if ok, _ := data.CheckPassword(u.Pass, password); ok {
				users = append(users, ne...)
			}
		}
	}

	if !checked {
		// take as long as a real check would, so the response time does
		// not say whether the account exists
		data.CheckPassword(noSuchUserHash(), password)
	}

	// Keep only users with a path to root, and order them by how close
	// they sit to the root. Sync replicates a downstream instance's user
	// nodes upstream, so an upstream can hold several users with the same
	// credentials; the caller authenticates as the first one returned, and
	// the user nearest the root is the one that belongs to this instance.
	type ranked struct {
		node  data.NodeEdge
		depth int
	}

	var found []ranked
	for _, u := range users {
		d := db.depthToRoot(u.ID)
		if d < 0 {
			continue
		}
		found = append(found, ranked{node: u, depth: d})
	}

	// ID breaks ties so that equally placed users resolve the same way on
	// every login rather than following map iteration order
	sort.Slice(found, func(i, j int) bool {
		if found[i].depth != found[j].depth {
			return found[i].depth < found[j].depth
		}
		return found[i].node.ID < found[j].node.ID
	})

	ret := make([]data.NodeEdge, 0, len(found))
	for _, f := range found {
		ret = append(ret, f.node)
	}

	return ret, nil
}

// userIsLocal reports whether a user node belongs to this instance rather
// than to a device in its tree. A user reachable from a device boundary is
// that device's user, wherever its password was set: an operator editing
// the password of a device's user in the upstream's UI is administering
// the device, not creating an account on the upstream. The instance's own
// users are the ones reachable from no device boundary.
func (db *DbJetStream) userIsLocal(id string) bool {
	return len(db.edgeCache.DeliveryBoundaries(id, db.meta.RootID)) == 0
}

var (
	noSuchUserOnce sync.Once
	noSuchUserVal  string
)

// noSuchUserHash is a hash to check a password against when no account
// matches, so the check costs the same either way.
func noSuchUserHash() string {
	noSuchUserOnce.Do(func() {
		noSuchUserVal, _ = data.HashPassword("no such user")
	})
	return noSuchUserVal
}

// depthToRoot returns the number of edges on the shortest undeleted path
// from a node to the root, or -1 when the node has no path to the root.
// The root node itself is at depth 0.
func (db *DbJetStream) depthToRoot(id string) int {
	visited := map[string]bool{id: true}
	frontier := []string{id}

	for depth := 0; len(frontier) > 0; depth++ {
		var next []string
		for _, n := range frontier {
			for _, e := range db.edgeCache.Parents(n) {
				if e.IsTombstone() {
					continue
				}
				if e.Up == "root" {
					return depth
				}
				if !visited[e.Up] {
					visited[e.Up] = true
					next = append(next, e.Up)
				}
			}
		}
		frontier = next
	}

	return -1
}

func (db *DbJetStream) initRoot(rootID string) (string, error) {
	log.Println("STORE: Initialize root node and admin user")

	if rootID == "" {
		rootID = data.NewID()
	}

	// set the instance identity before any writes so boundary and
	// origin routing resolve correctly during initialization
	db.meta.RootID = rootID

	// Create root node edge
	err := db.edgePoints(rootID, "root", data.Points{
		data.NewPointFloat(data.PointTypeTombstone, "", 0),
		data.NewPointString(data.PointTypeNodeType, "", data.NodeTypeDevice),
	})
	if err != nil {
		return "", fmt.Errorf("error sending root node edges: %w", err)
	}

	// Create admin user
	admin := data.User{
		ID:        data.NewID(),
		FirstName: "admin",
		LastName:  "user",
		Email:     data.DefaultUserEmail,
		Pass:      data.DefaultUserPass,
	}

	points := admin.ToPoints()

	err = db.nodePoints(admin.ID, points)
	if err != nil {
		return "", fmt.Errorf("error setting default user: %v", err)
	}

	err = db.edgePoints(admin.ID, rootID, data.Points{
		data.NewPointFloat(data.PointTypeTombstone, "", 0),
		data.NewPointString(data.PointTypeNodeType, "", data.NodeTypeUser),
	})
	if err != nil {
		return "", err
	}

	ctx := context.Background()
	_, err = db.metaKV.Put(ctx, "rootID", []byte(rootID))
	if err != nil {
		return "", fmt.Errorf("error setting meta rootID: %v", err)
	}

	return rootID, nil
}

// reset wipes all data and re-initializes.
func (db *DbJetStream) reset() error {
	ctx := context.Background()

	// Delete all boundary-origin streams
	streamLister := db.js.ListStreams(ctx)
	for si := range streamLister.Info() {
		if strings.HasPrefix(si.Config.Name, "inst_") ||
			strings.HasPrefix(si.Config.Name, "state_") {
			err := db.js.DeleteStream(ctx, si.Config.Name)
			if err != nil {
				return fmt.Errorf("error deleting stream %v: %v", si.Config.Name, err)
			}
		}
	}

	// Clear META KV
	err := db.metaKV.Purge(ctx, "rootID")
	if err != nil && !errors.Is(err, jetstream.ErrKeyNotFound) {
		return fmt.Errorf("error purging rootID: %v", err)
	}

	// Reset caches
	db.edgeCache.Reset()
	db.pointMu.Lock()
	db.pointCache = make(map[string]data.Points)
	db.pointOrigin = make(map[string]map[string]string)
	db.localPoints = make(map[string]bool)
	db.pointMu.Unlock()
	db.streamMu.Lock()
	db.streams = make(map[string]jetstream.Stream)
	db.states = make(map[string]jetstream.Stream)
	db.streamMu.Unlock()

	// Preserve root ID and re-initialize
	db.meta.RootID, err = db.initRoot(db.meta.RootID)
	if err != nil {
		return fmt.Errorf("error initializing root node: %v", err)
	}

	return nil
}

// Close is a no-op for JetStream (managed by the NATS server).
func (db *DbJetStream) Close() error {
	return nil
}

func (db *DbJetStream) rootNodeID() string {
	return db.meta.RootID
}

// isUnder reports whether a node is the anchor or sits below it, following
// every live edge upward. Mirror edges count: a node mirrored into a group
// is visible in that group. This is the scope check for requests in the
// user namespace, where the anchor is a node the user sits directly under.
func (db *DbJetStream) isUnder(id, anchor string) bool {
	if id == "" || anchor == "" {
		return false
	}

	visited := map[string]bool{id: true}
	frontier := []string{id}

	for len(frontier) > 0 {
		n := frontier[0]
		frontier = frontier[1:]
		if n == anchor {
			return true
		}
		for _, e := range db.edgeCache.Parents(n) {
			if e.IsTombstone() || visited[e.Up] {
				continue
			}
			visited[e.Up] = true
			frontier = append(frontier, e.Up)
		}
	}

	return false
}

// maxNodesDepth caps the depth a nodes request may ask for. The cap and the
// visited set below keep a request bounded whatever the tree looks like.
const maxNodesDepth = 64

// getNodesDepth is getNodes followed by the descendants of every node
// returned, down to depth levels below it. The type filter applies to the
// nodes named by the request only, and deleted nodes are left out of the
// descendants unless includeDel is set. The result is flat; the parent
// field of each node says where it goes. A node reached twice, through a
// mirror or a loop, is expanded once.
func (db *DbJetStream) getNodesDepth(parent, id, typ string, includeDel bool, depth int) ([]data.NodeEdge, error) {
	nodes, err := db.getNodes(nil, parent, id, typ, includeDel)
	if err != nil {
		return nodes, err
	}

	if depth > maxNodesDepth {
		depth = maxNodesDepth
	}

	frontier := nodes
	seen := map[string]bool{}
	for level := 0; level < depth && len(frontier) > 0; level++ {
		var next []data.NodeEdge
		for _, n := range frontier {
			if seen[n.ID] {
				continue
			}
			seen[n.ID] = true
			children, err := db.getNodes(nil, n.ID, "all", "", includeDel)
			if err != nil {
				return nodes, err
			}
			next = append(next, children...)
		}
		nodes = append(nodes, next...)
		frontier = next
	}

	return data.RemoveDuplicateNodesIDParent(nodes), nil
}

// Search limits: matches returned by default and at most, and how many
// nodes one search may visit before it stops descending.
const (
	defaultSearchLimit = 20
	maxSearchLimit     = 100
	maxSearchVisits    = 100000
)

// getNodesSearch finds nodes below anchor whose description, ID, or type
// matches query, so a client can pick a node it has not loaded. Matches
// are ranked: a description starting with the query, then one containing
// it, then an equal ID, then a type containing it. With typ set only nodes
// of that type are considered, and an empty query then lists them all,
// which is how a client finds every dashboard it may open. The reply
// carries each match's ancestors up to the anchor, one path each, so the
// client can show where a match sits; the anchor itself is not included.
func (db *DbJetStream) getNodesSearch(anchor, query string, limit int, typ string) ([]data.NodeEdge, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" && typ == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if limit > maxSearchLimit {
		limit = maxSearchLimit
	}

	type match struct {
		node data.NodeEdge
		rank int
	}
	var matches []match
	// parentOf records the edge each node was first reached through,
	// which is the path reported for it
	parentOf := map[string]string{}
	frontier := []string{anchor}
	visited := 0

	for level := 0; level < maxNodesDepth && len(frontier) > 0 && visited < maxSearchVisits; level++ {
		var next []string
		for _, id := range frontier {
			children, err := db.getNodes(nil, id, "all", "", false)
			if err != nil {
				return nil, err
			}
			for _, c := range children {
				visited++
				if _, seen := parentOf[c.ID]; seen || c.ID == anchor {
					continue
				}
				parentOf[c.ID] = c.Parent
				next = append(next, c.ID)
				if typ != "" && c.Type != typ {
					continue
				}
				if query == "" {
					matches = append(matches, match{c, 0})
				} else if r := searchRank(c, query); r >= 0 {
					matches = append(matches, match{c, r})
				}
			}
		}
		frontier = next
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return strings.ToLower(matches[i].node.Desc()) < strings.ToLower(matches[j].node.Desc())
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}

	var ret []data.NodeEdge
	included := map[string]bool{}
	for _, m := range matches {
		ret = append(ret, m.node)
		included[m.node.ID] = true
		for cur := m.node.Parent; cur != anchor && cur != "" && !included[cur]; cur = parentOf[cur] {
			included[cur] = true
			nodes, err := db.getNodes(nil, parentOf[cur], cur, "", false)
			if err != nil {
				return nil, err
			}
			ret = append(ret, nodes...)
		}
	}

	return ret, nil
}

// searchRank scores a node against a lower-cased query: 0 for a
// description starting with it, 1 for one containing it, 2 for an equal
// ID, 3 for a type containing it, and -1 for no match.
func searchRank(n data.NodeEdge, query string) int {
	desc := strings.ToLower(n.Points.Desc())
	switch {
	case desc != "" && strings.HasPrefix(desc, query):
		return 0
	case strings.Contains(desc, query):
		return 1
	case strings.ToLower(n.ID) == query:
		return 2
	case strings.Contains(strings.ToLower(n.Type), query):
		return 3
	}
	return -1
}

// edgeDeleted reports whether a set of edge points marks the edge deleted.
func edgeDeleted(points data.Points) bool {
	p, ok := points.Find(data.PointTypeTombstone, "")
	return ok && p.Val() > 0
}

// hasEdges reports whether a node has any edge at all, live or deleted. A
// node with none is new: it has no place in the tree yet, so no scope of
// its own.
func (db *DbJetStream) hasEdges(id string) bool {
	return len(db.edgeCache.Parents(id)) > 0
}

// wasUnder is isUnder following deleted edges as well, so a node that was
// deleted from a subtree still counts as belonging to it. This is what
// lets a user restore a node they deleted, and nothing more: a node that
// was never under the anchor is not reached.
func (db *DbJetStream) wasUnder(id, anchor string) bool {
	if id == "" || anchor == "" {
		return false
	}

	visited := map[string]bool{id: true}
	frontier := []string{id}

	for len(frontier) > 0 {
		n := frontier[0]
		frontier = frontier[1:]
		if n == anchor {
			return true
		}
		for _, e := range db.edgeCache.Parents(n) {
			if visited[e.Up] {
				continue
			}
			visited[e.Up] = true
			frontier = append(frontier, e.Up)
		}
	}

	return false
}

// userAnchors lists the nodes a user sits directly under: the parents of
// its live user edges, sorted. These are the subtrees a signed-in user may
// see, and the set the browser is granted when it connects.
func (db *DbJetStream) userAnchors(userID string) []string {
	set := map[string]bool{}
	for _, e := range db.edgeCache.Parents(userID) {
		if e.Type != data.NodeTypeUser || e.IsTombstone() || e.Up == "root" {
			continue
		}
		set[e.Up] = true
	}

	anchors := make([]string, 0, len(set))
	for a := range set {
		anchors = append(anchors, a)
	}
	sort.Strings(anchors)

	return anchors
}
