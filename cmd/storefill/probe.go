package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// The probes measure one operation each on a filled store, and report how
// long it took, the process's peak memory, and the longest stall another
// request saw while it ran. Run them under a memory limit to match a small
// host:
//
//	systemd-run --user --scope -p MemoryMax=600M storefill -dir <dir> -probe mirror

// probe runs one measurement on the instance's origin stream.
func probe(name, arg, dir string, js jetstream.JetStream, stream jetstream.Stream) {
	// the JetStream client gives a request 5 s unless its context has a
	// deadline, and these operations take longer
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()

	cfg := stream.CachedInfo().Config
	stateName := "state" + strings.TrimPrefix(cfg.Name, "inst")

	switch name {
	case "cap":
		// lower the per-subject limit, as the 0.37.0 trimmer did
		n, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			log.Fatal("-arg is the new messages per subject: ", err)
		}
		cfg.MaxMsgsPerSubject = n
		measure(ctx, dir, stream, func() {
			if _, err := js.UpdateStream(ctx, cfg); err != nil {
				log.Println("update:", err)
			}
		})

	case "uncap":
		cfg.MaxMsgsPerSubject = -1
		measure(ctx, dir, stream, func() {
			if _, err := js.UpdateStream(ctx, cfg); err != nil {
				log.Fatal("update: ", err)
			}
		})

	case "mirror":
		// add the state stream and wait for NATS to fill it
		measure(ctx, dir, stream, func() {
			state, err := js.CreateStream(ctx, jetstream.StreamConfig{
				Name:              stateName,
				Mirror:            &jetstream.StreamSource{Name: cfg.Name},
				MaxMsgsPerSubject: 1,
				Compression:       cfg.Compression,
			})
			if err != nil {
				log.Fatal("create state stream: ", err)
			}
			last := stream.CachedInfo().State.LastSeq
			for {
				info, err := state.Info(ctx)
				if err == nil && info.State.LastSeq >= last {
					log.Printf("state stream: %v messages, %.1f MB counted",
						info.State.Msgs, float64(info.State.Bytes)/1e6)
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		})

	case "seed":
		// add the state stream as a stream that sources new messages from
		// the history stream, and copy the newest message of each subject
		// into it, so NATS does not replay the whole history
		tok := strings.Split(cfg.Subjects[0], ".")
		stateSubjects := "state." + tok[1] + "." + tok[2] + ".>"
		// -arg none leaves the state stream uncompressed
		stateCompression := cfg.Compression
		if arg == "none" {
			stateCompression = jetstream.NoCompression
		}
		measure(ctx, dir, stream, func() {
			info, err := stream.Info(ctx, jetstream.WithSubjectFilter(">"))
			if err != nil {
				log.Fatal(err)
			}
			_, err = js.CreateStream(ctx, jetstream.StreamConfig{
				Name:     stateName,
				Subjects: []string{stateSubjects},
				Sources: []*jetstream.StreamSource{{
					Name:        cfg.Name,
					OptStartSeq: info.State.LastSeq + 1,
					SubjectTransforms: []jetstream.SubjectTransformConfig{{
						Source:      cfg.Subjects[0],
						Destination: stateSubjects,
					}},
				}},
				MaxMsgsPerSubject: 1,
				Compression:       stateCompression,
			})
			if err != nil {
				log.Fatal("create state stream: ", err)
			}
			seeded := 0
			for subject := range info.State.Subjects {
				msg, err := stream.GetLastMsgForSubject(ctx, subject)
				if err != nil {
					log.Fatal(subject, ": ", err)
				}
				out := nats.NewMsg("state" + strings.TrimPrefix(subject, "inst"))
				out.Data = msg.Data
				out.Header.Set("Siot-Seq", strconv.FormatUint(msg.Sequence, 10))
				// a subject that has already received a newer message
				// through the source keeps it
				_, err = js.PublishMsg(ctx, out, jetstream.WithExpectLastSequencePerSubject(0))
				if err != nil {
					log.Println("seed refused for", subject, ":", err)
					continue
				}
				seeded++
			}
			log.Printf("seeded %v of %v subjects", seeded, len(info.State.Subjects))
		})

	case "verify":
		// after NATS has caught up, the state stream must hold the newest
		// message of every subject in the history stream
		state, err := js.Stream(ctx, stateName)
		if err != nil {
			log.Fatal("no state stream: ", err)
		}
		measure(ctx, dir, stream, func() {
			info, err := stream.Info(ctx, jetstream.WithSubjectFilter(">"))
			if err != nil {
				log.Fatal(err)
			}
			for !copiedTo(ctx, state, info.State.LastSeq) {
				time.Sleep(50 * time.Millisecond)
			}
			wrong := 0
			for subject := range info.State.Subjects {
				want, err := stream.GetLastMsgForSubject(ctx, subject)
				if err != nil {
					log.Fatal(subject, ": ", err)
				}
				got, err := state.GetLastMsgForSubject(ctx, "state"+strings.TrimPrefix(subject, "inst"))
				if err != nil || string(got.Data) != string(want.Data) {
					wrong++
				}
			}
			log.Printf("verify: %v of %v subjects differ between state and history",
				wrong, len(info.State.Subjects))
		})

	case "load":
		// read the newest message of every subject, as the store does at
		// start-up, from the history stream or the state stream
		s := stream
		if arg == "state" {
			var err error
			if s, err = js.Stream(ctx, stateName); err != nil {
				log.Fatal("no state stream, run -probe mirror or seed first: ", err)
			}
		}
		measure(ctx, dir, stream, func() {
			info, err := s.Info(ctx, jetstream.WithSubjectFilter(">"))
			if err != nil {
				log.Fatal(err)
			}
			for subject := range info.State.Subjects {
				if _, err := s.GetLastMsgForSubject(ctx, subject); err != nil {
					log.Fatal(subject, ": ", err)
				}
			}
			log.Printf("read the newest message of %v subjects", len(info.State.Subjects))
		})

	case "age":
		// set an age limit that makes a share of the history too old, and
		// wait for NATS to expire it
		pct, err := strconv.ParseFloat(arg, 64)
		if err != nil {
			log.Fatal("-arg is the percent of history to expire: ", err)
		}
		st := stream.CachedInfo().State
		target := st.FirstSeq + uint64(float64(st.LastSeq-st.FirstSeq)*pct/100)
		msg, err := nextMsg(ctx, stream, target)
		if err != nil {
			log.Fatal(err)
		}
		cfg.MaxAge = time.Since(msg.Time)
		log.Printf("expiring up to sequence %v, age %v", msg.Sequence, cfg.MaxAge.Round(time.Millisecond))
		measure(ctx, dir, stream, func() {
			if _, err := js.UpdateStream(ctx, cfg); err != nil {
				log.Fatal("update: ", err)
			}
			for {
				info, err := stream.Info(ctx)
				if err == nil && info.State.FirstSeq >= msg.Sequence {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
		// leave the store with no age limit, so it does not keep expiring
		cfg.MaxAge = 0
		if _, err := js.UpdateStream(ctx, cfg); err != nil {
			log.Fatal("update: ", err)
		}

	case "write":
		// publish to the busy subjects, to compare with and without the
		// state stream
		n, err := strconv.Atoi(arg)
		if err != nil {
			log.Fatal("-arg is the number of messages: ", err)
		}
		root := strings.Split(cfg.Name, "_")[1]
		payload := make([]byte, 40)
		measure(ctx, dir, stream, func() {
			for i := 0; i < n; i++ {
				subject := fmt.Sprintf("inst.%v.%v.FILLBUSY%05d.p.value%v.0", root, root, (i%500)/10, i%10)
				// publishing at full speed outruns the server when it
				// also copies to the state stream, so wait and retry
				for {
					_, err := js.PublishAsync(subject, payload)
					if err == nil {
						break
					}
					if !errors.Is(err, jetstream.ErrTooManyStalledMsgs) {
						log.Fatal(err)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			<-js.PublishAsyncComplete()
			if state, err := js.Stream(ctx, stateName); err == nil {
				// wait for NATS to copy every message to the state stream
				last, _ := stream.Info(ctx)
				for !copiedTo(ctx, state, last.State.LastSeq) {
					time.Sleep(10 * time.Millisecond)
				}
			}
		})

	default:
		log.Fatal("unknown probe: ", name)
	}
}

// copiedTo reports whether the state stream has received the history
// stream's messages up to seq, as a mirror or through a source.
func copiedTo(ctx context.Context, state jetstream.Stream, seq uint64) bool {
	info, err := state.Info(ctx)
	if err != nil {
		return false
	}
	if info.Mirror != nil {
		return info.State.LastSeq >= seq
	}
	if len(info.Sources) == 0 {
		return false
	}
	// the newest message carries the history sequence it was copied from
	msg, err := state.GetMsg(ctx, info.State.LastSeq)
	if err != nil {
		return false
	}
	f := strings.Fields(msg.Header.Get("Nats-Stream-Source"))
	if len(f) < 2 {
		return false
	}
	n, _ := strconv.ParseUint(f[1], 10, 64)
	return n >= seq
}

// nextMsg returns the first message at or after seq, skipping removed ones.
func nextMsg(ctx context.Context, s jetstream.Stream, seq uint64) (*jetstream.RawStreamMsg, error) {
	return s.GetMsg(ctx, seq, jetstream.WithGetMsgSubject(">"))
}

// measure runs op while another request reads one stored message every 50 ms,
// as a credential lookup or a node read does, and logs how long op took, the
// longest that request waited, the process's peak memory, and what op wrote.
func measure(ctx context.Context, dir string, stream jetstream.Stream, op func()) {
	subject := strings.Replace(stream.CachedInfo().Config.Subjects[0], ">",
		"FILLIDLE00000.p.setting0.0", 1)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var waits []time.Duration
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			t := time.Now()
			rctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
			_, err := stream.GetLastMsgForSubject(rctx, subject)
			cancel()
			if err != nil && !errors.Is(err, jetstream.ErrMsgNotFound) {
				log.Println("request failed:", err)
			}
			waits = append(waits, time.Since(t))
		}
	}()

	before := dirBytes(dir)
	wrote := procIO("write_bytes")
	cpu := procCPU()
	start := time.Now()
	op()
	took := time.Since(start)
	close(stop)
	wg.Wait()

	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	var longest time.Duration
	if len(waits) > 0 {
		longest = waits[len(waits)-1]
	}
	log.Printf("took %v, CPU %v, longest stall %v, peak RSS %v MB, wrote %.1f MB, on disk %.1f -> %.1f MB",
		took.Round(time.Millisecond), (procCPU() - cpu).Round(10*time.Millisecond),
		longest.Round(time.Millisecond), procStatusKB("VmHWM")/1024,
		float64(procIO("write_bytes")-wrote)/1e6,
		float64(before)/1e6, float64(dirBytes(dir))/1e6)
}

// procStatusKB reads a kB field of /proc/self/status.
func procStatusKB(field string) int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, field+":") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				n, _ := strconv.ParseInt(f[1], 10, 64)
				return n
			}
		}
	}
	return 0
}

// procIO reads a field of /proc/self/io.
func procIO(field string) int64 {
	b, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, field+":") {
			n, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, field+":")), 10, 64)
			return n
		}
	}
	return 0
}

// procCPU is the user and system CPU time the process has used.
func procCPU() time.Duration {
	b, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return 0
	}
	// the fields after the command, which may hold spaces
	f := strings.Fields(string(b)[strings.LastIndex(string(b), ")")+1:])
	if len(f) < 13 {
		return 0
	}
	utime, _ := strconv.ParseInt(f[11], 10, 64)
	stime, _ := strconv.ParseInt(f[12], 10, 64)
	return time.Duration(utime+stime) * time.Second / 100
}
