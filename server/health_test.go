package server

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
)

// fakeHealth returns the results it is given in order, then keeps
// returning the last one.
type fakeHealth struct {
	mu      sync.Mutex
	results []error
	reports []string
}

func (f *fakeHealth) check() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.results[0]
	if len(f.results) > 1 {
		f.results = f.results[1:]
	}
	return r
}

func (f *fakeHealth) report(state string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, state)
	return nil
}

// A sustained failure is reported and the monitor keeps running, since a
// restart frees no space.
func TestHealthMonitorKeepsRunning(t *testing.T) {
	fail := errors.New("disk full")
	f := &fakeHealth{results: []error{nil, fail, nil, fail}}
	h := &healthMonitor{
		period: time.Millisecond,
		checks: []func() error{f.check},
		report: f.report,
	}

	stop := make(chan struct{})
	done := make(chan error)
	go func() { done <- h.run(stop) }()

	select {
	case err := <-done:
		t.Fatal("run stopped on a failure:", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	// each change of state is reported once: a single failure that cleared,
	// then the sustained one
	want := []string{"ok", "disk full", "ok", "disk full"}
	if len(f.reports) != len(want) {
		t.Fatalf("reports %q, want %q", f.reports, want)
	}
	for i := range want {
		if f.reports[i] != want[i] {
			t.Fatalf("reports %q, want %q", f.reports, want)
		}
	}
}

func TestHealthMonitorSkipsUnchangedState(t *testing.T) {
	f := &fakeHealth{results: []error{nil}}
	h := &healthMonitor{
		period: time.Millisecond,
		checks: []func() error{f.check},
		report: f.report,
		last:   healthOK,
	}

	stop := make(chan struct{})
	done := make(chan error)
	go func() { done <- h.run(stop) }()
	time.Sleep(20 * time.Millisecond)
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if len(f.reports) != 0 {
		t.Fatal("an unchanged healthy state was written:", f.reports)
	}
}

func TestWithHint(t *testing.T) {
	full := "write /data/jetstream/x: no space left on device"
	if got := withHint(full); !strings.Contains(got, "restart siot") {
		t.Fatal("disk full state has no hint:", got)
	}
	if got := withHint("disk full"); got != "disk full" {
		t.Fatal("other state changed:", got)
	}
}

func TestNatsHealthJetStreamDisabled(t *testing.T) {
	dir, err := os.MkdirTemp("", "siot-health-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	ns, err := server.NewServer(&server.Options{
		Port:      -1,
		JetStream: true,
		StoreDir:  dir,
		NoSigs:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	defer ns.Shutdown()
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("NATS server did not start")
	}

	check := natsHealth(ns)
	if err := check(); err != nil {
		t.Fatal("healthy server reported:", err)
	}

	if err := ns.DisableJetStream(); err != nil {
		t.Fatal(err)
	}
	if err := check(); err == nil {
		t.Fatal("server with JetStream off reported healthy")
	}
}

// When the store cannot record the state, the report fails after a timeout.
// It is not retried on every check, so it does not delay the next check.
func TestHealthMonitorReportFailureNotRetried(t *testing.T) {
	fail := errors.New("disk full")
	var mu sync.Mutex
	var reports int
	h := &healthMonitor{
		period: time.Millisecond,
		checks: []func() error{func() error { return fail }},
		report: func(string) error {
			mu.Lock()
			defer mu.Unlock()
			reports++
			return errors.New("timeout")
		},
	}

	stop := make(chan struct{})
	done := make(chan error)
	go func() { done <- h.run(stop) }()
	time.Sleep(20 * time.Millisecond)
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if reports != 1 {
		t.Fatalf("report called %v times, want 1", reports)
	}
}
