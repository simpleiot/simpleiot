package server

import (
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
)

const healthPeriodDefault = 30 * time.Second

// healthOK is the storeHealth value while the store accepts writes.
const healthOK = "ok"

// healthMonitor checks that the store still accepts writes. Each check runs
// every check function; the first error is the state. A change of state is
// logged and reported. A failure never stops the process: a restart frees no
// disk space, and the store trims its own history when it runs short (see
// store/trim.go).
type healthMonitor struct {
	period time.Duration
	checks []func() error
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
	t := time.NewTicker(h.period)
	defer t.Stop()

	for {
		err := h.check()
		state := healthOK
		if err != nil {
			state = withHint(err.Error())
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

// withHint adds what to do to a state that only a restart clears. After a
// write fails for lack of disk space, NATS keeps the error on the stream and
// refuses further writes to it until the server restarts, even once space has
// been freed.
func withHint(state string) string {
	if strings.Contains(state, "no space left on device") {
		return state + "; free disk space, then restart siot to resume writes"
	}
	return state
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
