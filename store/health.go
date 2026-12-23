package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// writeHealth records the most recent failed JetStream write and clears it
// on the next successful one. A store that has reached its JetStream storage
// limit refuses writes while the server's health check still reports ok, so
// the writes themselves are where that failure shows.
type writeHealth struct {
	mu    sync.Mutex
	err   error
	since time.Time
	// probe is a subject in the stream the failed write went to; see
	// probeSubject
	probe string
}

// record notes the result of a write. A publish to a subject no stream
// listens on says nothing about the disk, so it is left out.
func (h *writeHealth) record(subject string, err error) {
	if errors.Is(err, jetstream.ErrNoStreamResponse) {
		return
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	if err == nil {
		h.err = nil
		h.probe = ""
		return
	}

	if h.err == nil {
		h.since = time.Now()
	}
	h.err = err
	h.probe = probeSubject(subject)
}

// probeSubject returns the subject used to test whether the stream holding
// subject accepts writes again: inst.<boundary>.<origin>.health. It is in
// the same stream as the failed write, and it has neither the point nor the
// edge shape, so loading the stream and broadcasting its replicas skip it.
func probeSubject(subject string) string {
	tok := strings.SplitN(subject, ".", 4)
	if len(tok) < 3 || tok[0] != "inst" {
		return ""
	}
	return strings.Join(tok[:3], ".") + ".health"
}

// publish writes one message to the store and records the result.
func (db *DbJetStream) publish(ctx context.Context, subject string, payload []byte) error {
	_, err := db.js.Publish(ctx, subject, payload)
	db.health.record(subject, err)
	if insufficientResources(err) {
		db.kickTrim()
	}
	return err
}

// WriteHealth reports whether the store is accepting writes. After a failed
// write it writes a small probe message to the same stream, so a store that
// has recovered reports healthy without waiting for the next ordinary
// write. A healthy store is not probed, so the check adds no writes.
func (st *Store) WriteHealth() error {
	return st.db.writeHealth()
}

func (db *DbJetStream) writeHealth() error {
	db.health.mu.Lock()
	failed, probe, since, lastErr := db.health.err != nil, db.health.probe,
		db.health.since, db.health.err
	db.health.mu.Unlock()

	if !failed {
		return nil
	}

	if probe == "" {
		return fmt.Errorf("store writes failing since %v: %w",
			since.Format(time.RFC3339), lastErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	payload := []byte(time.Now().UTC().Format(time.RFC3339))
	if err := db.publish(ctx, probe, payload); err != nil {
		return fmt.Errorf("store writes failing since %v: %w",
			since.Format(time.RFC3339), err)
	}

	return nil
}
