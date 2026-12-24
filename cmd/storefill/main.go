// storefill writes a large JetStream store for measuring how the SIOT store
// behaves at scale: start-up time, trimming, and the memory each needs. It
// fills the origin stream of an instance that has been started once, with a
// few busy subjects and many subjects that are written once and then idle,
// which is the shape of a hub's store.
//
// Start siot once on an empty data directory to create the instance, stop it,
// then run:
//
//	go run ./cmd/storefill -dir <SIOT_DATA> -msgs 20000000
//
// siot must not be running on the directory.
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math"
	"math/rand"
	"path/filepath"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/data"
)

func main() {
	dir := flag.String("dir", "", "SIOT data directory of an instance that has been started once")
	msgs := flag.Int("msgs", 20_000_000, "messages to write to the busy subjects")
	busy := flag.Int("subjects", 500, "busy subjects, written in turn")
	idle := flag.Int("idle", 2000, "subjects written once, spread evenly through the busy messages")
	compression := flag.String("compression", "s2", "stream compression: s2 or none")
	pad := flag.Int("pad", 0, "bytes of text added to each busy message, to match a store with larger messages")
	probeName := flag.String("probe", "",
		"measure one operation in place of filling: cap, uncap, mirror, load, age, write")
	probeArg := flag.String("arg", "", "the probe's argument")
	flag.Parse()

	if *dir == "" {
		log.Fatal("-dir is required")
	}

	ns, err := server.NewServer(&server.Options{
		DontListen:        true,
		NoSigs:            true,
		JetStream:         true,
		JetStreamMaxStore: 1 << 60,
		StoreDir:          *dir,
	})
	if err != nil {
		log.Fatal("error creating NATS server: ", err)
	}
	start := time.Now()
	ns.Start()
	defer ns.WaitForShutdown()
	defer ns.Shutdown()
	if !ns.ReadyForConnections(time.Minute) {
		log.Fatal("NATS server did not start")
	}
	log.Printf("NATS server opened the store in %v", time.Since(start).Round(time.Millisecond))

	nc, err := nats.Connect("", nats.InProcessServer(ns))
	if err != nil {
		log.Fatal("error connecting: ", err)
	}
	defer nc.Close()

	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(8192))
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()

	kv, err := js.KeyValue(ctx, "META")
	if err != nil {
		log.Fatal("no instance in this directory, start siot on it once: ", err)
	}
	entry, err := kv.Get(ctx, "rootID")
	if err != nil {
		log.Fatal("no instance in this directory, start siot on it once: ", err)
	}
	root := string(entry.Value())

	cfg := jetstream.StreamConfig{
		Name:     "inst_" + root + "_" + root,
		Subjects: []string{fmt.Sprintf("inst.%v.%v.>", root, root)},
	}
	if *compression == "s2" {
		cfg.Compression = jetstream.S2Compression
	}
	if s, err := js.Stream(ctx, cfg.Name); err == nil {
		// keep the instance's own settings
		cfg = s.CachedInfo().Config
	}
	stream, err := js.CreateOrUpdateStream(ctx, cfg)
	if err != nil {
		log.Fatal("error creating stream: ", err)
	}

	if *probeName != "" {
		log.Printf("peak RSS after opening the store: %v MB", procStatusKB("VmHWM")/1024)
		probe(*probeName, *probeArg, *dir, js, stream)
		return
	}

	// padding that compresses about as well as stored points do: words drawn
	// from a small vocabulary
	rng := rand.New(rand.NewSource(1))
	words := make([]string, 64)
	for i := range words {
		words[i] = fmt.Sprintf("%07x ", rng.Uint32()&0xfffffff)
	}
	padding := func() string {
		var b strings.Builder
		for b.Len() < *pad {
			b.WriteString(words[rng.Intn(len(words))])
		}
		return b.String()
	}

	publish := func(node, typ string, value float64) {
		p := data.NewPointFloat(typ, "0", value)
		if *pad > 0 && strings.HasPrefix(node, "FILLBUSY") {
			p = data.NewPointString(typ, "0", padding())
		}
		p.Time = time.Now()
		pts := data.Points{p}
		subject := fmt.Sprintf("inst.%v.%v.%v.p.%v.0", root, root, node, typ)
		if _, err := js.PublishAsync(subject, pts.Encode()); err != nil {
			log.Fatal("error publishing: ", err)
		}
	}

	// an idle subject is written once and never again, like a setting, so its
	// only message can sit anywhere in the history
	idleEvery := 0
	if *idle > 0 {
		idleEvery = max(*msgs / *idle, 1)
	}

	log.Printf("writing %v messages to %v busy subjects and %v idle subjects in %v",
		*msgs, *busy, *idle, cfg.Name)
	fillStart := time.Now()
	mark := *msgs / 20
	for i := 0; i < *msgs; i++ {
		if idleEvery > 0 && i%idleEvery == 0 && i/idleEvery < *idle {
			n := i / idleEvery
			publish(fmt.Sprintf("FILLIDLE%05d", n/10), fmt.Sprintf("setting%v", n%10), float64(n))
		}

		s := i % *busy
		// a slowly changing reading, like a sensor
		v := 20 + 5*math.Sin(float64(i)/float64(*busy)/600) + float64(s)/100
		publish(fmt.Sprintf("FILLBUSY%05d", s/10), fmt.Sprintf("value%v", s%10), v)

		if mark > 0 && (i+1)%mark == 0 {
			select {
			case <-js.PublishAsyncComplete():
			case <-time.After(time.Minute):
				log.Fatal("timeout waiting for publishes")
			}
			info, err := stream.Info(ctx)
			if err != nil {
				log.Fatal(err)
			}
			log.Printf("%3d%%: sequence %v at %v", (i+1)/mark*5, info.State.LastSeq,
				time.Now().Format(time.RFC3339Nano))
		}
	}
	select {
	case <-js.PublishAsyncComplete():
	case <-time.After(time.Minute):
		log.Fatal("timeout waiting for publishes")
	}
	took := time.Since(fillStart)

	info, err := stream.Info(ctx)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("done in %v (%.0f msgs/s): %v messages, %v subjects, %.1f MB counted, %.1f MB on disk",
		took.Round(time.Second), float64(*msgs)/took.Seconds(),
		info.State.Msgs, info.State.NumSubjects,
		float64(info.State.Bytes)/1e6, float64(dirBytes(*dir))/1e6)
}

// dirBytes is the size of every file under dir.
func dirBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			n += info.Size()
		}
		return nil
	})
	return n
}
