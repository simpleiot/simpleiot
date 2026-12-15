package server

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
)

const (
	healthPeriodDefault = 30 * time.Second
	// healthFailLimit is how many checks in a row may fail before the
	// process exits, so a brief error can clear without a restart
	healthFailLimit = 3
)

// healthOK is the storeHealth value while the store accepts writes.
const healthOK = "ok"

// healthMonitor checks that the store still accepts writes. Each check runs
// every check function; the first error is the state. A change of state is
// logged and reported, and a failure that lasts failLimit checks ends run
// with an error, which exits the process so a supervisor restarts it.
type healthMonitor struct {
	period    time.Duration
	failLimit int
	checks    []func() error
	// report records a change of state. It goes through the store, so it
	// may fail, after a timeout, when the store is the problem. That is
	// logged and not retried, so it does not delay the next check.
	report func(state string) error
	// last is the state already reported, so an unchanged state is not
	// written again
	last string
}

func (h *healthMonitor) check() error {
	for _, c := range h.checks {
		if err := c(); err != nil {
			return err
		}
	}
	return nil
}

// run checks at once, then every period, until stop is closed.
func (h *healthMonitor) run(stop <-chan struct{}) error {
	fails := 0
	t := time.NewTicker(h.period)
	defer t.Stop()

	for {
		err := h.check()
		state := healthOK
		if err != nil {
			state = err.Error()
			fails++
		} else {
			fails = 0
		}

		if err != nil && fails >= h.failLimit {
			return fmt.Errorf("store unhealthy for %v checks: %w", fails, err)
		}

		if state != h.last {
			if err != nil {
				log.Println("Store health:", state)
			} else if h.last != "" {
				log.Println("Store health: ok")
			}
			if rerr := h.report(state); rerr != nil {
				log.Println("Store health: could not record state:", rerr)
			}
			h.last = state
		}

		select {
		case <-stop:
			return nil
		case <-t.C:
		}
	}
}

// natsHealth checks the embedded NATS server: it accepts connections,
// JetStream is enabled, and every stream was recovered and has no write
// error. A full disk leaves a write error on the stream, and a permission
// error turns JetStream off; both show here. A write refused because the
// store reached its storage limit does not, so Store.WriteHealth covers it.
func natsHealth(s *server.Server) func() error {
	return func() error {
		st := s.Healthz(&server.HealthzOptions{})
		if st.Status == "ok" {
			return nil
		}
		if st.Error != "" {
			return fmt.Errorf("NATS %v: %v", st.Status, st.Error)
		}
		msgs := make([]string, 0, len(st.Errors))
		for _, e := range st.Errors {
			msgs = append(msgs, e.Error)
		}
		if len(msgs) == 0 {
			return errors.New("NATS " + st.Status)
		}
		return fmt.Errorf("NATS %v: %v", st.Status, strings.Join(msgs, "; "))
	}
}
