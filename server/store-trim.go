package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/store"
)

// StoreTrimOptions are the settings of TrimStore.
type StoreTrimOptions struct {
	// DataDir is the directory siot keeps its data in, SIOT_DATA.
	DataDir string
	// OlderThan is the age past which history is removed.
	OlderThan time.Duration
	// DryRun reports what would be removed and changes nothing.
	DryRun bool
	// Out receives the report.
	Out io.Writer
}

// TrimStore removes history older than an age from the store in a data
// directory while siot is stopped. It starts only the embedded NATS server,
// without listeners, and sets the age on each history stream as the trimmer
// does (store.TrimHistory). Current values are in the state streams and are
// not removed.
func TrimStore(o StoreTrimOptions) error {
	dir := o.DataDir
	if dir == "" {
		dir = "jetstream"
	}
	if _, err := os.Stat(filepath.Join(dir, "jetstream")); err != nil {
		return fmt.Errorf("no store in %v: %w", dir, err)
	}

	unlock, err := lockStore(dir)
	if err != nil {
		return err
	}
	defer unlock()

	ns, err := server.NewServer(&server.Options{
		DontListen:        true,
		NoSigs:            true,
		JetStream:         true,
		JetStreamMaxStore: jetStreamMaxStore,
		StoreDir:          dir,
	})
	if err != nil {
		return fmt.Errorf("error setting up nats server: %w", err)
	}

	start := time.Now()
	ns.Start()
	defer func() {
		ns.Shutdown()
		ns.WaitForShutdown()
	}()
	if !ns.ReadyForConnections(10 * time.Second) {
		return errors.New("NATS server failed to start")
	}
	fmt.Fprintf(o.Out, "opened the store in %v\n", time.Since(start).Round(time.Millisecond))

	nc, err := nats.Connect("", nats.InProcessServer(ns))
	if err != nil {
		return fmt.Errorf("error connecting to the store: %w", err)
	}
	defer nc.Close()

	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}

	usage := func(when string) {
		counted, onDisk, err := storeUsage(ns)()
		if err != nil {
			fmt.Fprintf(o.Out, "error measuring the store: %v\n", err)
			return
		}
		fmt.Fprintf(o.Out, "%v: %.1f MB on disk, %.1f MB before compression\n",
			when, float64(onDisk)/1e6, float64(counted)/1e6)
	}

	usage("before")
	err = store.TrimHistory(context.Background(), js, o.OlderThan, o.DryRun,
		func(line string) { fmt.Fprintln(o.Out, line) })
	if err != nil {
		return err
	}
	if !o.DryRun {
		usage("after")
	}
	return nil
}
