package client

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/simpleiot/simpleiot/data"
)

// Sync represents a sync node config
type Sync struct {
	ID          string `node:"id"`
	Parent      string `node:"parent"`
	Description string `point:"description"`
	URI         string `point:"uri"`
	AuthToken   string `point:"authToken"`
	// PubKey is this instance's device key, shown so it can be enrolled on
	// the upstream. The client maintains it; the key is used whenever no
	// AuthToken is set.
	PubKey string `point:"pubKey" record:"config"`
	// EnrollToken lets an instance whose key is not enrolled ask the
	// upstream for a credential; see docs/user/sync.md.
	EnrollToken string `point:"enrollToken"`
	// CACert is a PEM certificate the upstream's TLS chain has to be
	// signed by. Empty trusts the system certificate store.
	CACert string `point:"caCert"`
	// Error says why the upstream is not connected when the reason is not
	// going to fix itself, such as a refused credential. The client
	// maintains it.
	Error string `point:"error"`
	// Online is set while the upstream connection is up. The client
	// maintains it, so its time is when the connection came up or
	// dropped.
	Online         bool `point:"online"`
	Disabled       bool `point:"disabled"`
	SyncCount      int  `point:"syncCount"`
	SyncCountReset bool `point:"syncCountReset" record:"config"`
	// TxBytes and RxBytes total the traffic on the upstream
	// connection, including TLS and NATS protocol overhead. The client
	// maintains them and reports every BytesReportPeriod seconds.
	TxBytes      float64 `point:"txBytes"`
	RxBytes      float64 `point:"rxBytes"`
	TxBytesReset bool    `point:"txBytesReset" record:"config"`
	RxBytesReset bool    `point:"rxBytesReset" record:"config"`
	// BytesReportPeriod is how often, in seconds, TxBytes and RxBytes
	// are reported. Unset reports hourly.
	BytesReportPeriod float64 `point:"bytesReportPeriod"`
}

// SyncClient handles a connection to an upstream instance by
// replicating boundary-origin streams (ADR-7 Stage 3):
//
//   - push: this instance's origin stream for its root boundary
//     (inst_<X>_<X>) is copied into a replica stream on the upstream,
//     using a durable consumer on the local stream so a reconnect
//     resumes where it left off.
//   - pull: upstream-origin streams for this instance's boundary
//     (inst_<X>_<o>, o != X — e.g. configuration the upstream wrote
//     for this instance) are copied into local replica streams, using
//     durable consumers on the upstream streams.
//
// The store on each side consumes replica streams, merges tips into
// its caches, and re-broadcasts changes locally (see store/replica.go).
// No instance ever writes remote data into its own origin streams, so
// echo between instances is impossible by construction.
type SyncClient struct {
	nc            *nats.Conn
	config        Sync
	stop          chan struct{}
	newPoints     chan NewPoints
	newEdgePoints chan NewPoints
	chConnected   chan bool
	chClosed      chan struct{}

	rootLocal data.NodeEdge
	ncRemote  *nats.Conn
	sessions  int

	// counter totals upstream traffic across reconnects
	counter *ConnCounter

	sessionCancel context.CancelFunc
	sessionDone   chan struct{}
}

// syncBytesReportDefault is how often the sync client reports upstream
// traffic totals when the node does not set a period. The report is
// itself synced upstream, so it is kept infrequent for metered links.
const syncBytesReportDefault = time.Hour

// SyncErrorPending is the sync node's error while an enrollment waits for
// approval on the upstream.
const SyncErrorPending = "enrollment pending approval on upstream"

// SyncErrorRefused is the sync node's error when the upstream refuses its
// credential: the key is not enrolled, or its credential is disabled.
const SyncErrorRefused = "credential refused by upstream"

// SyncRefusedRetry is how long to wait before connecting again after the
// upstream closed the connection for good, which is what happens when it
// refuses the credential twice. A refused key is not going to start
// working by trying faster. Tests shorten it.
var SyncRefusedRetry = time.Minute

// NewSyncClient constructor
func NewSyncClient(nc *nats.Conn, config Sync) Client {
	return &SyncClient{
		nc:            nc,
		config:        config,
		stop:          make(chan struct{}),
		newPoints:     make(chan NewPoints),
		newEdgePoints: make(chan NewPoints),
		chConnected:   make(chan bool),
		chClosed:      make(chan struct{}, 1),
		counter:       &ConnCounter{},
	}
}

// Run the main logic for this client and blocks until stopped
func (up *SyncClient) Run() error {
	var err error
	up.rootLocal, err = GetRootNode(up.nc)
	if err != nil {
		return fmt.Errorf("error getting root node: %v", err)
	}

	// continue the totals saved on the node
	up.counter.SetSent(uint64(up.config.TxBytes))
	up.counter.SetRecv(uint64(up.config.RxBytes))

	bytesTicker := time.NewTicker(up.bytesReportPeriod())
	defer bytesTicker.Stop()

	connectTimer := time.NewTimer(time.Millisecond * 10)
	connected := false
	// a stored online point outlives a crash, and nothing is connected yet
	up.setOnline(false)

done:
	for {
		select {
		case <-up.stop:
			log.Println("Stopping sync client:", up.config.Description)
			break done

		case <-bytesTicker.C:
			up.reportBytes()

		case <-connectTimer.C:
			err := up.connect()
			if err != nil {
				log.Printf("Sync connect failure: %v: %v\n",
					up.config.Description, err)
				connectTimer.Reset(30 * time.Second)
			}

		case conn := <-up.chConnected:
			if conn && !connected {
				connected = true
				up.setError("")
				up.setOnline(true)
				up.startSession()
			} else if !conn && connected {
				connected = false
				up.setOnline(false)
				up.stopSession()
			}

		case <-up.chClosed:
			// the client gave up reconnecting (the upstream refused
			// it twice, typically because the credential was
			// revoked); keep running standalone and try again later
			connected = false
			up.setOnline(false)
			up.stopSession()
			refused := up.ncRemote != nil &&
				errors.Is(up.ncRemote.LastError(), nats.ErrAuthorization)
			up.disconnect()
			retry := SyncRefusedRetry
			if refused {
				up.setError(SyncErrorRefused)
				if up.config.AuthToken == "" && up.config.EnrollToken != "" {
					if up.enroll() {
						// approved: connect again straight away
						retry = 10 * time.Millisecond
					}
				}
			}
			log.Printf("Sync %v: upstream closed the connection, retrying in %v\n",
				up.config.Description, retry)
			connectTimer.Reset(retry)

		case pts := <-up.newPoints:
			err := data.MergePoints(pts.ID, pts.Points, &up.config)
			if err != nil {
				log.Println("error merging new points:", err)
			}

			for _, p := range pts.Points {
				switch p.Type {
				case data.PointTypeURI,
					data.PointTypeAuthToken,
					data.PointTypeEnrollToken,
					data.PointTypeDisabled,
					data.PointTypePubKey:
					// we need to restart the sync connection
					connected = false
					up.setOnline(false)
					up.stopSession()
					up.disconnect()
					connectTimer.Reset(10 * time.Millisecond)
				case data.PointTypeBytesReportPeriod:
					bytesTicker.Reset(up.bytesReportPeriod())
				}
			}

			if up.config.SyncCountReset {
				up.config.SyncCount = 0
				up.config.SyncCountReset = false

				points := data.Points{
					data.NewPointFloat(data.PointTypeSyncCount, "", 0),
					data.NewPointFloat(data.PointTypeSyncCountReset, "", 0),
				}

				err = SendSamples(up.nc, up.config.ID, up.config, points, false)
				if err != nil {
					log.Println("Error resetting sync count:", err)
				}
			}

			if up.config.TxBytesReset {
				up.config.TxBytesReset = false
				up.counter.SetSent(0)
				up.reportBytes()

				err = SendSamples(up.nc, up.config.ID, up.config,
					data.Points{data.NewPointFloat(data.PointTypeTxBytesReset, "", 0)}, false)
				if err != nil {
					log.Println("Error resetting sync tx bytes:", err)
				}
			}

			if up.config.RxBytesReset {
				up.config.RxBytesReset = false
				up.counter.SetRecv(0)
				up.reportBytes()

				err = SendSamples(up.nc, up.config.ID, up.config,
					data.Points{data.NewPointFloat(data.PointTypeRxBytesReset, "", 0)}, false)
				if err != nil {
					log.Println("Error resetting sync rx bytes:", err)
				}
			}

		case pts := <-up.newEdgePoints:
			err := data.MergeEdgePoints(pts.ID, pts.Parent, pts.Points, &up.config)
			if err != nil {
				log.Println("error merging new edge points:", err)
			}
		}
	}

	up.stopSession()
	up.disconnect()
	up.setOnline(false)
	up.reportBytes()

	return nil
}

// Stop sends a signal to the Run function to exit
func (up *SyncClient) Stop(_ error) {
	close(up.stop)
}

// Points is called by the Manager when new points for this
// node are received.
func (up *SyncClient) Points(nodeID string, points []data.Point) {
	up.newPoints <- NewPoints{nodeID, "", points}
}

// EdgePoints is called by the Manager when new edge points for this
// node are received.
func (up *SyncClient) EdgePoints(nodeID, parentID string, points []data.Point) {
	up.newEdgePoints <- NewPoints{nodeID, parentID, points}
}

func (up *SyncClient) connect() error {
	if up.config.Disabled {
		log.Printf("Sync %v disabled", up.config.Description)
		return nil
	}

	opts := EdgeOptions{
		URI:       up.config.URI,
		AuthToken: up.config.AuthToken,
		NoEcho:    true,
		Connected: func() {
			up.chConnected <- true
			log.Printf("Sync: %v: Remote Connected: %v\n",
				up.config.Description, up.config.URI)
		},
		Disconnected: func() {
			up.chConnected <- false
			log.Printf("Sync: %v: Remote Disconnected\n", up.config.Description)
		},
		Reconnected: func() {
			up.chConnected <- true
			log.Printf("Sync: %v: Remote Reconnected\n", up.config.Description)
		},
		Closed: func() {
			log.Printf("Sync: %v: Remote Closed\n", up.config.Description)
			select {
			case up.chClosed <- struct{}{}:
			default:
			}
		},
	}

	opts.CACert = up.config.CACert
	opts.Counter = up.counter

	if up.config.AuthToken == "" {
		// no token: connect with this instance's device key, which the
		// server signs with on this instance's behalf
		pubKey, err := GetDeviceKey(up.nc)
		if err != nil {
			log.Printf("Sync %v: no device key, connecting without credentials: %v",
				up.config.Description, err)
		} else {
			opts.NkeyPub = pubKey
			opts.NkeySign = DeviceSigner(up.nc)
			if pubKey != up.config.PubKey {
				up.config.PubKey = pubKey
				err := SendSamples(up.nc, up.config.ID, up.config,
					data.Points{data.NewPointString(data.PointTypePubKey, "", pubKey)}, false)
				if err != nil {
					log.Println("Error sending sync pubKey:", err)
				}
			}
		}
	}

	var err error
	up.ncRemote, err = EdgeConnect(opts)

	if err != nil {
		return fmt.Errorf("error connecting to upstream NATS: %v", err)
	}

	return nil
}

// bytesReportPeriod is the traffic report period, bounded so a period
// point of any value is safe to build a ticker from.
func (up *SyncClient) bytesReportPeriod() time.Duration {
	return pointDuration(up.config.BytesReportPeriod, time.Second,
		syncBytesReportDefault, time.Second)
}

// reportBytes sends the upstream traffic totals to the sync node when
// they have changed since the last report.
func (up *SyncClient) reportBytes() {
	sent := float64(up.counter.Sent())
	recv := float64(up.counter.Recv())
	if sent == up.config.TxBytes && recv == up.config.RxBytes {
		return
	}
	up.config.TxBytes = sent
	up.config.RxBytes = recv

	err := SendSamples(up.nc, up.config.ID, up.config, data.Points{
		data.NewPointFloat(data.PointTypeTxBytes, "", sent),
		data.NewPointFloat(data.PointTypeRxBytes, "", recv),
	}, false)
	if err != nil {
		log.Println("Error sending sync bytes:", err)
	}
}

// enroll asks the upstream for a credential for this instance's key using
// the sync node's enrollment token, and reports whether it was approved.
func (up *SyncClient) enroll() bool {
	pubKey, err := GetDeviceKey(up.nc)
	if err != nil {
		up.setError("enrollment failed: no device key")
		return false
	}

	desc, _ := up.rootLocal.Points.Text(data.PointTypeDescription, "")

	reply, err := Enroll(up.config.URI, pubKey, DeviceSigner(up.nc), EnrollRequest{
		Token:       up.config.EnrollToken,
		DeviceID:    up.rootLocal.ID,
		PubKey:      pubKey,
		Description: desc,
	})
	if err != nil {
		log.Printf("Sync %v: enrollment failed: %v\n", up.config.Description, err)
		up.setError("enrollment failed: " + err.Error())
		return false
	}

	log.Printf("Sync %v: enrollment %v\n", up.config.Description, reply.Status)
	if reply.Status == EnrollApproved {
		return true
	}

	up.setError(SyncErrorPending)
	return false
}

// setError records why the upstream is not connected, or clears it, on
// the sync node.
func (up *SyncClient) setError(msg string) {
	if up.config.Error == msg {
		return
	}
	up.config.Error = msg
	err := SendSamples(up.nc, up.config.ID, up.config,
		data.Points{data.NewPointString(data.PointTypeError, "", msg)}, false)
	if err != nil {
		log.Println("Error sending sync error:", err)
	}
}

// setOnline records on the sync node whether the upstream connection is
// up, sending the point only when it changes.
func (up *SyncClient) setOnline(online bool) {
	if up.config.Online == online {
		return
	}
	up.config.Online = online
	err := SendSamples(up.nc, up.config.ID, up.config,
		data.Points{data.NewPointFloat(data.PointTypeOnline, "", data.BoolToFloat(online))}, false)
	if err != nil {
		log.Println("Error sending sync online:", err)
	}
}

func (up *SyncClient) disconnect() {
	if up.ncRemote != nil {
		up.ncRemote.Close()
		up.ncRemote = nil
	}

	// a close we asked for is not a refusal
	select {
	case <-up.chClosed:
	default:
	}
}

func (up *SyncClient) startSession() {
	if up.sessionDone != nil {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	up.sessionCancel = cancel
	up.sessionDone = done
	up.sessions++

	// report the number of replication sessions started; a healthy
	// connection has a low count
	up.config.SyncCount = up.sessions
	points := data.Points{
		data.NewPointFloat(data.PointTypeSyncCount, "", float64(up.sessions)),
	}
	err := SendSamples(up.nc, up.config.ID, up.config, points, false)
	if err != nil {
		log.Println("Error sending sync count:", err)
	}

	ncRemote := up.ncRemote
	go func() {
		defer close(done)
		err := up.runSession(ctx, ncRemote)
		if err != nil && ctx.Err() == nil {
			log.Printf("Sync %v: session error: %v\n",
				up.config.Description, err)
		}
	}()
}

func (up *SyncClient) stopSession() {
	if up.sessionDone == nil {
		return
	}
	up.sessionCancel()
	<-up.sessionDone
	up.sessionCancel = nil
	up.sessionDone = nil
}

// runSession runs one replication session over a connected upstream.
func (up *SyncClient) runSession(ctx context.Context, ncRemote *nats.Conn) error {
	X := up.rootLocal.ID

	rootRemote, err := GetRootNode(ncRemote)
	if err != nil {
		return fmt.Errorf("error getting upstream root: %v", err)
	}

	// adoption: make sure this instance exists in the upstream tree.
	// The edge lives in the upstream's boundary (its origin streams);
	// a plain (untagged) edge message makes the upstream persist it as
	// its own write. If the upstream deleted us (tombstoned edge), we
	// stay detached — only the upstream can restore the edge.
	nodes, err := GetNodes(ncRemote, "all", X, "", true)
	if err != nil && err != data.ErrDocumentNotFound {
		return fmt.Errorf("error checking upstream for our node: %v", err)
	}
	if len(nodes) == 0 {
		log.Printf("Sync %v: announcing this instance upstream\n",
			up.config.Description)
		err = SendEdgePoints(ncRemote, X, rootRemote.ID, data.Points{
			data.NewPointFloat(data.PointTypeTombstone, "", 0),
			data.NewPointString(data.PointTypeNodeType, "", data.NodeTypeDevice),
		}, true)
		if err != nil {
			return fmt.Errorf("error announcing instance upstream: %v", err)
		}
	}

	jsLocal, err := jetstream.New(up.nc)
	if err != nil {
		return fmt.Errorf("error creating local JetStream context: %v", err)
	}
	jsRemote, err := jetstream.New(ncRemote)
	if err != nil {
		return fmt.Errorf("error creating remote JetStream context: %v", err)
	}

	// A pump can stop while the connection stays up: its pull iterator
	// fails, for example, after a network outage too short for the
	// connection to notice. Nothing else would start it again, so
	// restart both pumps; the durable consumers resume where they left
	// off.
	for {
		err := up.runPumps(ctx, jsLocal, jsRemote, rootRemote.ID)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil && !errors.Is(err, errPumpStopped) {
			return err
		}
		log.Printf("Sync %v: %v, restarting replication in %v\n",
			up.config.Description, err, pumpRestartPeriod)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(pumpRestartPeriod):
		}
	}
}

// errPumpStopped wraps the error that stopped a pump while its session was
// still running.
var errPumpStopped = errors.New("replication stopped")

// pumpRestartPeriod is how long a session waits before restarting its pumps
// after one of them stopped.
const pumpRestartPeriod = 5 * time.Second

// runPumps replicates in both directions until ctx ends, returning nil, or
// until a pump stops on its own, returning an error that wraps
// errPumpStopped. An error starting the push pump is returned as is.
func (up *SyncClient) runPumps(ctx context.Context, jsLocal, jsRemote jetstream.JetStream,
	rootRemoteID string) error {

	// the pumps' goroutines end with this call, so a pump still
	// retrying a window cannot overlap the ones a restart starts
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	X := up.rootLocal.ID
	desc := up.config.Description

	// push our origin stream for our root boundary upstream
	push, err := runPump(ctx, jsLocal, jsRemote, desc, X, X, rootRemoteID)
	if err != nil {
		return fmt.Errorf("error starting push replication: %v", err)
	}
	defer push.Stop()

	// pull the stream the upstream writes our configuration to; the
	// upstream creates it when it adopts us, so it is named rather than
	// discovered
	var pullStopped <-chan error
	pull, err := runPump(ctx, jsRemote, jsLocal, desc, X, rootRemoteID, X)
	if err != nil {
		log.Printf("Sync %v: no configuration from upstream until it reconnects: %v\n",
			desc, err)
	} else {
		defer pull.Stop()
		pullStopped = pull.Stopped()
	}

	select {
	case <-ctx.Done():
		return nil
	case err := <-push.Stopped():
		return fmt.Errorf("%w: push: %w", errPumpStopped, err)
	case err := <-pullStopped:
		return fmt.Errorf("%w: pull: %w", errPumpStopped, err)
	}
}

// pumpWindowSize is how many messages a pump sends before waiting for the
// receiving server to confirm them. Windowing is what makes a first sync of a
// large stream practical: the round trips overlap instead of running one at a
// time. It stays well under the JetStream client's default limit on
// outstanding async publishes.
const pumpWindowSize = 256

// pumpPullExpiry is how long a pump's pull request stays open on an idle
// stream before it is renewed. Each renewal and each idle heartbeat (every
// 30 s, the longest Messages allows; Fetch allows up to half the expiry)
// crosses the link to the upstream, so a long expiry keeps an idle
// connection quiet. A lost connection is caught
// by the reconnect, which starts a new session and new pumps.
const pumpPullExpiry = 5 * time.Minute

// pumpRetryPeriod is how long a pump waits before resending a window the
// receiving side did not accept.
const pumpRetryPeriod = 5 * time.Second

// pumpMsg is the part of a JetStream message a pump uses. It is an interface
// so the window logic can be exercised without a server.
type pumpMsg interface {
	Subject() string
	Data() []byte
	Ack() error
}

// asyncPublisher is the part of a JetStream context a pump uses.
type asyncPublisher interface {
	PublishAsync(subject string, payload []byte,
		opts ...jetstream.PublishOpt) (jetstream.PubAckFuture, error)
}

// pump is a running copy of one stream, started by runPump.
type pump struct {
	it       jetstream.MessagesContext
	stopped  chan error
	stopping atomic.Bool
}

// Stop shuts the pump down.
func (p *pump) Stop() {
	p.stopping.Store(true)
	p.it.Stop()
}

// Stopped receives the error that stopped the pump when it stops on its own,
// rather than through Stop or the end of its context.
func (p *pump) Stopped() <-chan error {
	return p.stopped
}

// sendWindow publishes every message in a window, waits for the receiving
// server to confirm all of them, and acknowledges the source messages only
// once every publish has succeeded. Acknowledging none of them on failure is
// what keeps ordering intact: the durable consumer redelivers the whole window
// in the order it was stored, so a resend can never place an older point after
// a newer one. That matters because the receiving store reads the last message
// on a subject as that subject's current value.
func sendWindow(ctx context.Context, dst asyncPublisher, window []pumpMsg) error {
	if len(window) == 0 {
		return nil
	}

	futures := make([]jetstream.PubAckFuture, 0, len(window))
	for _, m := range window {
		f, err := dst.PublishAsync(m.Subject(), m.Data())
		if err != nil {
			return fmt.Errorf("error publishing %v: %w", m.Subject(), err)
		}
		futures = append(futures, f)
	}

	// every message is in flight, so waiting on the futures in turn costs
	// about one round trip for the window rather than one per message
	for i, f := range futures {
		select {
		case err := <-f.Err():
			return fmt.Errorf("error replicating %v: %w", window[i].Subject(), err)
		case <-f.Ok():
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	for _, m := range window {
		if err := m.Ack(); err != nil {
			return fmt.Errorf("error acking %v: %w", m.Subject(), err)
		}
	}

	return nil
}

// runPump copies messages from a boundary-origin stream on src into the
// same-named replica stream on dst, preserving subjects. A durable
// consumer on src (named for the receiving instance) makes the copy
// resumable: after a disconnect, only unacknowledged messages are
// redelivered. Messages move in windows and are acknowledged only after dst
// confirms every write in the window; a window that fails is resent rather
// than skipped, so the receiving stream sees each subject in source order.
//
// When the durable consumer has a backlog, the pump first sends the current
// values from the state stream (see sendState), so the receiving side has
// them without waiting for the backlog, and has the ones whose history has
// aged out.
func runPump(ctx context.Context, src, dst jetstream.JetStream,
	desc, boundary, origin, durableFor string) (*pump, error) {

	name := HistoryStreamName(boundary, origin)

	// make sure the replica stream exists on the receiving side —
	// create only, never update: the receiving instance's store owns
	// stream configuration (retention etc.) and applies its policy
	// when it discovers the stream
	_, err := dst.Stream(ctx, name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		_, err = dst.CreateStream(ctx, jetstream.StreamConfig{
			Name:     name,
			Subjects: []string{fmt.Sprintf("inst.%v.%v.>", boundary, origin)},
		})
		if err != nil && !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			return nil, fmt.Errorf("error creating replica stream %v: %v", name, err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("error checking replica stream %v: %v", name, err)
	}

	s, err := src.Stream(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("error getting source stream %v: %v", name, err)
	}

	c, err := s.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Durable:   "sync-" + durableFor,
		AckPolicy: jetstream.AckExplicitPolicy,
	})
	if err != nil {
		return nil, fmt.Errorf("error creating sync consumer on %v: %v", name, err)
	}

	// a backlog means the receiving side is behind. Messages at or below
	// the ack floor have been received already.
	backlog, floor := false, uint64(0)
	if info := c.CachedInfo(); info != nil {
		backlog = info.NumPending > 0 || info.NumAckPending > 0
		floor = info.AckFloor.Stream
	}

	// read once, before any goroutine starts: tests change them
	windowDelay := pumpWindowDelay
	inactive := stateInactive

	it, err := c.Messages(jetstream.PullMaxMessages(pumpWindowSize),
		jetstream.PullExpiry(pumpPullExpiry))
	if err != nil {
		return nil, fmt.Errorf("error iterating %v: %v", name, err)
	}

	p := &pump{it: it, stopped: make(chan error, 1)}

	go func() {
		for {
			window, caughtUp, err := fillWindow(it)
			if err != nil {
				// report it unless the pump was stopped or the session
				// ended: the iterator can also fail on its own while the
				// connection stays up
				if ctx.Err() == nil && !p.stopping.Load() {
					p.stopped <- err
				}
				return
			}

			if backlog {
				// before the first window is sent and acknowledged, so
				// a session that ends here sends the current values
				// again
				backlog = false
				// read after the window was fetched: the history only
				// loses messages from its oldest end, so a window that
				// starts after this first sequence follows on what the
				// receiving side has
				oldest := uint64(math.MaxUint64)
				if info, err := s.Info(ctx); err == nil {
					oldest = info.State.FirstSeq
				}
				if since, send := stateSince(window, caughtUp, floor, oldest); send {
					// the window waits meanwhile, so tell the server it
					// is still in hand and must not be delivered again
					hold := func() {
						for _, m := range window {
							if w, ok := m.(interface{ InProgress() error }); ok {
								_ = w.InProgress()
							}
						}
					}
					sent, err := sendState(ctx, src, dst, boundary, origin, since, inactive, hold)
					switch {
					case ctx.Err() != nil:
						return
					case err != nil:
						log.Printf("Sync %v: %v: no current values ahead of the "+
							"history: %v\n", desc, name, err)
					default:
						log.Printf("Sync %v: %v: sent %v current values ahead of the "+
							"history, ack floor %v\n", desc, name, sent, floor)
					}
				}
			}

			// resend until it lands: moving on would let a later
			// message overtake this window on the receiving side
			if !sendUntilAccepted(ctx, dst, name, window) {
				return
			}

			if windowDelay > 0 {
				select {
				case <-ctx.Done():
					return
				case <-time.After(windowDelay):
				}
			}
		}
	}()

	return p, nil
}

// sendUntilAccepted sends a window, resending it until the receiving side
// accepts it. It returns false if ctx ended first.
func sendUntilAccepted(ctx context.Context, dst asyncPublisher, name string, window []pumpMsg) bool {
	for {
		err := sendWindow(ctx, dst, window)
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}
		log.Printf("Sync: error replicating %v, retrying: %v\n", name, err)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(pumpRetryPeriod):
		}
	}
}

// pumpWindowDelay holds a pump back between windows. It is zero except in
// tests, which use it to keep a backlog in flight.
var pumpWindowDelay time.Duration

// fillWindow collects up to a full window from the iterator, returning early
// once the source has nothing further waiting so a caught-up pump does not sit
// on a partial window. caughtUp reports that the window ends with nothing
// left waiting.
func fillWindow(it jetstream.MessagesContext) (window []pumpMsg, caughtUp bool, err error) {
	window = make([]pumpMsg, 0, pumpWindowSize)

	for len(window) < pumpWindowSize {
		msg, err := it.Next()
		if err != nil {
			return nil, false, err
		}
		window = append(window, msg)

		if meta, err := msg.Metadata(); err == nil && meta.NumPending == 0 {
			return window, true, nil
		}
	}

	return window, false, nil
}

// stateInactive is how long the server keeps the consumer sendState reads
// after it finishes. The consumer is left to expire rather than deleted,
// since a device is not granted consumer deletion on its upstream.
var stateInactive = 30 * time.Second

// stateSince decides which current values a pump with a backlog sends ahead
// of its history, from the first window of that history. send is false when
// the window is the whole backlog and follows on what the receiving side
// has, which then needs nothing ahead of it. Otherwise since is the time to
// send them from, nil for all of them.
//
// The first message of the window is the oldest the receiving side has not
// seen, so every current value it lacks was stored at that time or later.
// That holds only while the window follows directly on what the receiving
// side acknowledged. History that aged out in between may have held a
// current value older than the window, and the pump then sends them all. It
// shows in one of two ways: the window does not start right after the ack
// floor, or, since the server moves the floor past messages it removes, the
// window starts at the oldest message the history holds.
func stateSince(window []pumpMsg, caughtUp bool, floor, oldest uint64) (since *time.Time, send bool) {
	if len(window) == 0 {
		return nil, false
	}

	first, ok := window[0].(interface {
		Metadata() (*jetstream.MsgMetadata, error)
	})
	if !ok {
		return nil, true
	}
	meta, err := first.Metadata()
	if err != nil {
		return nil, true
	}
	if seq := meta.Sequence.Stream; seq != floor+1 || seq <= oldest {
		return nil, true
	}
	if caughtUp {
		return nil, false
	}

	return &meta.Timestamp, true
}

// stateMsg is a state stream message, presented to sendWindow under the
// storage subject it was copied from. Its consumer takes no acknowledgments.
type stateMsg struct {
	jetstream.Msg
}

func (m stateMsg) Subject() string { return StorageSubject(m.Msg.Subject()) }
func (m stateMsg) Ack() error      { return nil }

// sendState sends the receiving side the current value of each subject in a
// boundary-origin stream, read from its state stream, and returns how many it
// sent. since limits them to values stored at that time or later.
//
// The values are published on their storage subjects, like the history, so
// the receiving side stores them. That matters for a subject whose history
// aged out before the pump reached it: this is then the only copy sent. A
// subject that still has history is sent again when the history reaches it,
// and the receiving store keeps the newer point of the two.
//
// The pump sends these before its history, not alongside it, so a current
// value can never arrive after a newer history message and replace it as the
// subject's last stored value. hold is called after each batch, for the
// caller to keep the history it is holding back from being delivered again.
func sendState(ctx context.Context, src jetstream.JetStream, dst asyncPublisher,
	boundary, origin string, since *time.Time, inactive time.Duration,
	hold func()) (int, error) {

	name := StateStreamName(boundary, origin)

	cfg := jetstream.ConsumerConfig{
		AckPolicy:         jetstream.AckNonePolicy,
		InactiveThreshold: inactive,
	}
	if since != nil {
		cfg.DeliverPolicy = jetstream.DeliverByStartTimePolicy
		cfg.OptStartTime = since
	}

	c, err := src.CreateConsumer(ctx, name, cfg)
	if err != nil {
		return 0, fmt.Errorf("error reading %v: %w", name, err)
	}

	sent := 0
	for {
		batch, err := c.FetchNoWait(pumpWindowSize)
		if err != nil {
			return sent, fmt.Errorf("error reading %v: %w", name, err)
		}

		var window []pumpMsg
		pending := uint64(0)
		for msg := range batch.Messages() {
			window = append(window, stateMsg{msg})
			if meta, err := msg.Metadata(); err == nil {
				pending = meta.NumPending
			}
		}
		if err := batch.Error(); err != nil {
			return sent, fmt.Errorf("error reading %v: %w", name, err)
		}
		if len(window) == 0 {
			return sent, nil
		}

		if !sendUntilAccepted(ctx, dst, name, window) {
			return sent, ctx.Err()
		}
		sent += len(window)
		hold()

		if pending == 0 {
			return sent, nil
		}
	}
}
