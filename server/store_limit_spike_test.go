package server

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// This file is the canary for how nats-server accounts for stored bytes. The
// store's design depends on two facts it pins down:
//
//   - JetStream counts a message's uncompressed size against JetStreamMaxStore,
//     so a compressed store reaches that limit long before it fills the disk.
//   - A write past the limit is refused with error 10023.
//
// SIOT therefore sets JetStreamMaxStore out of reach and measures the disk
// instead (see jetStreamMaxStore in nats-server.go).

func TestSpikeStoreLimitCountsUncompressedBytes(t *testing.T) {
	const limit = 48 * 1024 * 1024

	dir, err := os.MkdirTemp("", "siot-limit-spike")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	ns, err := server.NewServer(&server.Options{
		Host:              "127.0.0.1",
		Port:              -1,
		NoSigs:            true,
		JetStream:         true,
		StoreDir:          dir,
		JetStreamMaxStore: limit,
	})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	t.Cleanup(ns.Shutdown)
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("server not ready")
	}

	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)

	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	_, err = js.CreateStream(ctx, jetstream.StreamConfig{
		Name:        "fill",
		Subjects:    []string{"fill.>"},
		Compression: jetstream.S2Compression,
	})
	if err != nil {
		t.Fatal(err)
	}

	// a payload that compresses well, like repeated point values
	payload := make([]byte, 4096)
	refused := false
	for i := 0; i < 2*limit/len(payload); i++ {
		_, err := js.Publish(ctx, "fill.a", payload)
		if err == nil {
			continue
		}
		var apiErr *jetstream.APIError
		if !errors.As(err, &apiErr) || apiErr.ErrorCode != 10023 {
			t.Fatalf("write %v failed with %v, want error 10023", i, err)
		}
		refused = true
		break
	}
	if !refused {
		t.Fatal("no write was refused at the store limit")
	}

	j, err := ns.Jsz(nil)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := dirBytes(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("limit %v, counted %v, on disk %v", limit, j.Store, onDisk)

	if j.Store < limit*9/10 {
		t.Errorf("counted %v bytes at the limit of %v, want close to the limit",
			j.Store, limit)
	}
	if onDisk > uint64(limit)/2 {
		t.Errorf("store holds %v bytes on disk at a limit of %v: the limit "+
			"now follows compressed bytes, so review jetStreamMaxStore", onDisk, limit)
	}
}
