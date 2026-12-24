package store

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/client"
)

// Each boundary-origin stream has a state stream beside it:
// state_<boundary>_<origin> keeps one message per subject, the newest. The
// NATS server copies every message written to the history stream into it, so
// SIOT still publishes each point once.
//
// The two streams separate current state from history. The history stream
// can then be limited by age, which removes whole blocks from its oldest
// end, and no limit on it can remove a current value. The state stream stays
// small however long the history grows, so reading every current value at
// start-up does not read the history.
//
// The state stream is fed by a source, not a mirror. NATS fills a mirror by
// replaying its whole origin, which on a large history takes minutes and
// more memory than a small host has. A source can start at the next new
// message, and the store copies the newest message of each existing subject
// once (see seedStateStream).

// stateSeededKey marks, in a state stream's metadata, that the newest
// message of each subject its history held when it was created has been
// copied in.
const stateSeededKey = "siot-seeded"

// sourceHeader is the header the NATS server sets on a message it copied
// from a source: the origin stream's name, then the message's sequence
// there, then the filter and transform.
const sourceHeader = "Nats-Stream-Source"

// stateCaptureSubject is the subject space a state stream captures.
func stateCaptureSubject(boundaryID, originID string) string {
	return fmt.Sprintf("state.%v.%v.>", boundaryID, originID)
}

// ensureStateStream returns the state stream of a history stream, creating
// and seeding it first when needed.
func (db *DbJetStream) ensureStateStream(ctx context.Context,
	history jetstream.Stream) (jetstream.Stream, error) {

	cfg := history.CachedInfo().Config
	boundary, origin, ok := streamBoundaryOrigin(cfg)
	if !ok {
		return nil, fmt.Errorf("%v is not a boundary-origin stream", cfg.Name)
	}
	name := client.StateStreamName(boundary, origin)

	db.streamMu.Lock()
	state, ok := db.states[name]
	db.streamMu.Unlock()
	if ok {
		return state, nil
	}

	state, err := db.js.Stream(ctx, name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		state, err = db.createStateStream(ctx, history, name)
	}
	if err != nil {
		return nil, fmt.Errorf("error getting state stream %v: %w", name, err)
	}

	if state.CachedInfo().Config.Metadata[stateSeededKey] == "" {
		if err := db.seedStateStream(ctx, history, state); err != nil {
			return nil, fmt.Errorf("error seeding state stream %v: %w", name, err)
		}
	}

	db.streamMu.Lock()
	db.states[name] = state
	db.streamMu.Unlock()

	return state, nil
}

// createStateStream creates the state stream of a history stream. NATS
// copies into it every message written to the history from here on; what
// the history already holds is left to seedStateStream.
func (db *DbJetStream) createStateStream(ctx context.Context,
	history jetstream.Stream, name string) (jetstream.Stream, error) {

	info, err := history.Info(ctx)
	if err != nil {
		return nil, err
	}
	boundary, origin, _ := streamBoundaryOrigin(info.Config)

	source := &jetstream.StreamSource{
		Name: info.Config.Name,
		SubjectTransforms: []jetstream.SubjectTransformConfig{{
			Source:      streamCaptureSubject(boundary, origin),
			Destination: stateCaptureSubject(boundary, origin),
		}},
	}
	cfg := jetstream.StreamConfig{
		Name:              name,
		Subjects:          []string{stateCaptureSubject(boundary, origin)},
		Sources:           []*jetstream.StreamSource{source},
		MaxMsgsPerSubject: 1,
		Compression:       db.compressionForStream(name),
	}
	if info.State.LastSeq > 0 {
		source.OptStartSeq = info.State.LastSeq + 1
	} else {
		// nothing to copy
		cfg.Metadata = map[string]string{stateSeededKey: "1"}
	}

	state, err := db.js.CreateStream(ctx, cfg)
	if errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
		return db.js.Stream(ctx, name)
	}
	return state, err
}

// seedStateStream copies the newest message of each subject in a history
// stream into its state stream, then marks the state stream as seeded. It
// costs one read of each subject's newest message, which is what loading
// current values from the history cost at every start before state streams.
//
// A copy is accepted only while its subject is empty in the state stream, so
// a subject NATS has already copied a newer message to keeps it, and seeding
// again after an interruption changes nothing.
func (db *DbJetStream) seedStateStream(ctx context.Context, history, state jetstream.Stream) error {
	start := time.Now()
	name := state.CachedInfo().Config.Name

	// the client gives a request without a deadline five seconds, and this
	// lists every subject of a stream that may be large
	lctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	info, err := history.Info(lctx, jetstream.WithSubjectFilter(">"))
	if err != nil {
		return err
	}

	if len(info.State.Subjects) > 0 {
		log.Printf("STORE: copying %v current values into %v",
			len(info.State.Subjects), name)
	}

	for subject := range info.State.Subjects {
		msg, err := history.GetLastMsgForSubject(lctx, subject)
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("%v: %w", subject, err)
		}

		_, err = db.js.Publish(lctx, client.StateSubject(subject), msg.Data,
			jetstream.WithExpectLastSequencePerSubject(0))
		if err != nil && !wrongLastSequence(err) {
			return fmt.Errorf("%v: %w", subject, err)
		}
	}

	sinfo, err := state.Info(lctx)
	if err != nil {
		return err
	}
	cfg := sinfo.Config
	if cfg.Metadata == nil {
		cfg.Metadata = map[string]string{}
	}
	cfg.Metadata[stateSeededKey] = "1"
	if _, err := db.js.UpdateStream(lctx, cfg); err != nil {
		return err
	}

	if len(info.State.Subjects) > 0 {
		log.Printf("STORE: copied current values into %v in %v",
			name, time.Since(start).Round(time.Millisecond))
	}

	return nil
}

// wrongLastSequence reports whether a publish was refused because its
// subject already holds a message.
func wrongLastSequence(err error) bool {
	var apiErr *jetstream.APIError
	return errors.As(err, &apiErr) &&
		apiErr.ErrorCode == jetstream.JSErrCodeStreamWrongLastSequence
}

// stateFetch is how many stored messages one request reads. A request
// returns what the stream holds without waiting for more.
const stateFetch = 1000

// readState passes every message in a state stream to fn, under the storage
// subject it was copied from. It returns how many it read and the history
// sequence to continue from: the state stream holds the newest message of
// each subject up to the one before it, and messages from it on may not have
// been copied yet (see readHistoryTail).
func (db *DbJetStream) readState(ctx context.Context, state jetstream.Stream,
	fn func(subject string, payload []byte)) (count int, next uint64, err error) {

	info, err := state.Info(ctx)
	if err != nil {
		return 0, 0, err
	}

	// the history up to where the source started is covered by seeding
	next = 1
	if src := info.Config.Sources; len(src) > 0 && src[0].OptStartSeq > next {
		next = src[0].OptStartSeq
	}

	if info.State.Msgs == 0 {
		return 0, next, nil
	}

	c, err := state.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{})
	if err != nil {
		return 0, next, err
	}

	for {
		batch, err := c.FetchNoWait(stateFetch)
		if err != nil {
			return count, next, err
		}

		got, pending := 0, uint64(0)
		for msg := range batch.Messages() {
			got++
			count++
			fn(client.StorageSubject(msg.Subject()), msg.Data())

			if seq := sourceSequence(msg.Headers()); seq >= next {
				next = seq + 1
			}
			if meta, err := msg.Metadata(); err == nil {
				pending = meta.NumPending
			}
		}
		if err := batch.Error(); err != nil {
			return count, next, err
		}
		if got == 0 || pending == 0 {
			return count, next, nil
		}
	}
}

// sourceSequence returns the history sequence a state stream message was
// copied from, 0 for a message the store seeded.
func sourceSequence(h nats.Header) uint64 {
	f := strings.Fields(h.Get(sourceHeader))
	if len(f) < 2 {
		return 0
	}
	seq, _ := strconv.ParseUint(f[1], 10, 64)
	return seq
}

// readHistoryTail passes the messages of a history stream from sequence
// next on to fn, and returns the sequence after the last one. NATS copies a
// message to the state stream shortly after it is stored, so after an
// unclean stop the newest history may not be in the state stream yet; this
// reads that part. It is empty on most starts.
func (db *DbJetStream) readHistoryTail(ctx context.Context, history jetstream.Stream,
	next uint64, fn func(subject string, payload []byte)) (uint64, error) {

	info, err := history.Info(ctx)
	if err != nil {
		return next, err
	}
	if next > info.State.LastSeq {
		return info.State.LastSeq + 1, nil
	}

	c, err := history.OrderedConsumer(ctx, jetstream.OrderedConsumerConfig{
		DeliverPolicy: jetstream.DeliverByStartSequencePolicy,
		OptStartSeq:   next,
	})
	if err != nil {
		return next, err
	}

	for {
		batch, err := c.FetchNoWait(stateFetch)
		if err != nil {
			return next, err
		}

		got, pending := 0, uint64(0)
		for msg := range batch.Messages() {
			got++
			fn(msg.Subject(), msg.Data())
			if meta, err := msg.Metadata(); err == nil {
				pending = meta.NumPending
				next = meta.Sequence.Stream + 1
			}
		}
		if err := batch.Error(); err != nil {
			return next, err
		}
		if got == 0 || pending == 0 {
			return next, nil
		}
	}
}
