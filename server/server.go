package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/oklog/run"
	"github.com/simpleiot/simpleiot/api"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/store"
	"github.com/simpleiot/simpleiot/ui"
)

// ErrServerStopped is returned when the server is stopped
var ErrServerStopped = errors.New("Server stopped")

// Options used for starting Simple IoT
type Options struct {
	StoreFile         string
	ResetStore        bool
	DataDir           string
	HTTPPort          string
	DebugHTTP         bool
	DebugLifecycle    bool
	NatsServer        string
	NatsDisableServer bool
	NatsPort          int
	// NatsMonitorPort is the NATS monitoring port, bound to loopback; zero
	// turns it off.
	NatsMonitorPort int
	// NatsWSPort is the NATS WebSocket port, bound to loopback and reached
	// through the HTTP port's proxy. Zero picks a free port.
	NatsWSPort int
	// NatsWSOrigins lists the origins allowed to open a NATS WebSocket,
	// such as https://siot.example.com. Empty allows any origin; the
	// browser still has to present a user JWT.
	NatsWSOrigins []string
	// NatsMQTTPort enables the built-in MQTT broker on this port. Zero, the
	// default, leaves it off.
	NatsMQTTPort int
	// NatsTLSCert and NatsTLSKey are a certificate chain and key the NATS,
	// MQTT, and WebSocket listeners serve; NatsTLSDir is a directory to
	// find the pair in instead (see findPair). Either way the files are
	// reloaded when they change. Nothing set leaves the listeners in the
	// clear.
	NatsTLSCert string
	NatsTLSKey  string
	NatsTLSDir  string
	// NatsTLSDomain, when set, has the certificate for that name obtained
	// from an ACME CA and renewed, with the HTTP-01 challenge answered on
	// the HTTP port; see acmeCerts. NatsTLSEmail is the contact registered
	// with the CA, and NatsTLSCA its directory URL, Let's Encrypt when
	// empty.
	NatsTLSDomain  string
	NatsTLSEmail   string
	NatsTLSCA      string
	NatsTLSTimeout float64
	AuthToken      string
	// DeviceAuth is DeviceAuthOptional (the default) or DeviceAuthRequired;
	// see server/auth.go.
	DeviceAuth     string
	ParticleAPIKey string
	AppVersion     string
	OSVersionField string
	LogNats        bool
	Dev            bool
	CustomUIDir    string
	CustomUIFS     fs.FS
	UIAssetsDebug  bool
	// ProvisioningDir is a directory of YAML files applied at start-up and
	// whenever they change. Empty disables reading files from disk; file nodes
	// under the provisioning node are still applied.
	ProvisioningDir string
	// ProvisioningInterval is how often to look for changes that the directory
	// watch and the tree subscription might have missed. Zero uses a default.
	ProvisioningInterval time.Duration
	// ProvisioningDisable turns provisioning off entirely, including file
	// nodes in the tree, for an instance that should only be configured
	// through the UI or the API.
	ProvisioningDisable bool
	// optional ID (must be unique) for this instance, otherwise, one is generated
	ID string
	// StoreMaxAge is how long the store keeps history; 0 uses the default
	// (one year), negative means unlimited. Current values are always
	// kept.
	StoreMaxAge time.Duration
	// StoreCompression selects file store compression: "" uses the
	// default (s2), "s2" is explicit, "none" disables it.
	StoreCompression string
	// StoreSyncInterval overrides the JetStream file sync interval
	// (power-loss durability window); zero keeps the NATS default (2m).
	StoreSyncInterval time.Duration
	// StoreSyncAlways fsyncs every write, for edge devices with
	// unreliable power, at a write-throughput cost.
	StoreSyncAlways bool
}

// Server represents a SIOT server process
type Server struct {
	nc                 *nats.Conn
	options            Options
	natsServer         *server.Server
	storeUnlock        func()
	startNats          time.Duration
	clientTLS          *tls.Config
	acmeHandler        http.Handler
	auth               *authorizer
	clients            *client.RunGroup
	chNatsClientClosed chan struct{}
	chStop             chan struct{}
	chWaitStart        chan struct{}
	// chStoreLoaded is closed once the store has loaded its current
	// values, which takes longer as the store grows
	chStoreLoaded chan struct{}
}

// checkPortsAvailable returns an error naming the first listener port that is
// already taken, usually by another siot instance.
func checkPortsAvailable(o Options) error {
	check := func(name, addr string) error {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return fmt.Errorf("%s address %s is already in use (is another instance of siot already running?): %w", name, addr, err)
		}
		_ = ln.Close()
		return nil
	}

	if !o.NatsDisableServer {
		natsPort := o.NatsPort
		if natsPort == 0 {
			natsPort = server.DEFAULT_PORT
		}
		if natsPort > 0 {
			if err := check("NATS", fmt.Sprintf(":%d", natsPort)); err != nil {
				return err
			}
		}
		if o.NatsMonitorPort > 0 {
			if err := check("NATS monitoring", fmt.Sprintf("127.0.0.1:%d", o.NatsMonitorPort)); err != nil {
				return err
			}
		}
		if o.NatsWSPort > 0 {
			if err := check("NATS WebSocket", fmt.Sprintf("127.0.0.1:%d", o.NatsWSPort)); err != nil {
				return err
			}
		}
		if o.NatsMQTTPort > 0 {
			if err := check("NATS MQTT", fmt.Sprintf(":%d", o.NatsMQTTPort)); err != nil {
				return err
			}
		}
	}

	if o.HTTPPort != "" && o.HTTPPort != "0" {
		if err := check("HTTP", ":"+o.HTTPPort); err != nil {
			return err
		}
	}

	return nil
}

// NewServer creates a new server. It starts the embedded NATS server, which
// loads the JetStream store, and waits for it to accept connections before
// connecting the server side NATS client.
func NewServer(o Options) (*Server, *nats.Conn, error) {
	if o.ID != "" {
		if err := data.ValidID(o.ID); err != nil {
			return nil, nil, fmt.Errorf("instance ID: %w", err)
		}
	}

	if err := checkPortsAvailable(o); err != nil {
		return nil, nil, err
	}

	chNatsClientClosed := make(chan struct{})

	auth := newAuthorizer(o.AuthToken, o.DeviceAuth)

	var natsServer *server.Server
	// releases the lock on the store the embedded server uses
	storeUnlock := func() {}
	// how long the embedded server took to start, which is the time
	// JetStream took to open the store
	var startNats time.Duration
	// the loopback client's and WebSocket proxy's configuration for the
	// listeners, nil when they are in the clear
	var clientTLS *tls.Config
	// the ACME challenge route on the HTTP port, nil without ACME
	var acmeHandler http.Handler

	if !o.NatsDisableServer {
		certs, err := newCertSource(o)
		if err != nil {
			return nil, nil, err
		}
		var serverTLS *tls.Config
		if certs != nil {
			serverTLS = serverTLSConfig(certs)
			clientTLS = clientTLSConfig(certs)
		}
		if a, ok := certs.(*acmeCerts); ok {
			acmeHandler = a.Handler()
			a.warm()
		}

		jsDir := o.DataDir
		if jsDir == "" {
			jsDir = "jetstream"
		}

		// one process uses a store at a time
		storeUnlock, err = lockStore(jsDir)
		if err != nil {
			return nil, nil, err
		}

		natsServer, err = newNatsServer(natsServerOptions{
			Port:         o.NatsPort,
			HTTPPort:     o.NatsMonitorPort,
			WSPort:       o.NatsWSPort,
			WSOrigins:    o.NatsWSOrigins,
			MQTTPort:     o.NatsMQTTPort,
			Auth:         auth,
			AuthEnabled:  o.AuthToken != "",
			TLSConfig:    serverTLS,
			TLSTimeout:   o.NatsTLSTimeout,
			StoreDir:     jsDir,
			ID:           o.ID,
			SyncInterval: o.StoreSyncInterval,
			SyncAlways:   o.StoreSyncAlways,
		})
		if err != nil {
			storeUnlock()
			return nil, nil, fmt.Errorf("error setting up nats server: %v", err)
		}

		// Start returns once JetStream has loaded the store, which takes
		// longer as the store grows. Connecting the client after this keeps
		// its reconnect limit and the start-up timeouts from running out
		// during the load.
		natsStart := time.Now()
		natsServer.Start()
		startNats = time.Since(natsStart)
		log.Printf("NATS server opened the store in %v", startNats.Round(time.Millisecond))
		if !natsServer.ReadyForConnections(10 * time.Second) {
			natsServer.Shutdown()
			storeUnlock()
			return nil, nil, fmt.Errorf("NATS server failed to start")
		}

		// the WebSocket port may have been picked by the kernel; the HTTP
		// server's proxy needs the one it got
		o.NatsWSPort, err = natsWSPort(natsServer)
		if err != nil {
			natsServer.Shutdown()
			storeUnlock()
			return nil, nil, err
		}
	}

	// the server's own connection to its embedded server verifies the
	// certificate the listeners serve rather than a name, since the
	// certificate is for the public name and the connection is over
	// loopback
	var tlsOpt nats.Option = func(*nats.Options) error { return nil }
	if clientTLS != nil {
		tlsOpt = nats.Secure(clientTLS)
	}

	// start the server side nats client
	nc, err := nats.Connect(o.NatsServer,
		tlsOpt,
		nats.Timeout(10*time.Second),
		nats.PingInterval(60*5*time.Second),
		nats.MaxPingsOutstanding(5),
		nats.ReconnectBufSize(5*1024*1024),
		nats.SetCustomDialer(&net.Dialer{
			KeepAlive: -1,
		}),
		nats.Token(o.AuthToken),
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(60),
		nats.ErrorHandler(func(_ *nats.Conn,
			sub *nats.Subscription, err error) {
			var subject string
			if sub != nil {
				subject = sub.Subject
			}
			log.Printf("Server NATS client error, sub: %v, err: %s\n", subject, err)
		}),
		nats.CustomReconnectDelay(func(attempts int) time.Duration {
			log.Println("Server NATS client reconnect attempt #", attempts)
			return time.Millisecond * 250
		}),
		nats.ReconnectHandler(func(_ *nats.Conn) {
			log.Println("Server NATS client: reconnected")
		}),
		nats.ClosedHandler(func(_ *nats.Conn) {
			log.Println("Server NATS client: closed")
			close(chNatsClientClosed)
		}),
		nats.ConnectHandler(func(_ *nats.Conn) {
			log.Println("Server NATS client: connected")
		}),
	)

	return &Server{
		nc:                 nc,
		options:            o,
		natsServer:         natsServer,
		storeUnlock:        storeUnlock,
		startNats:          startNats,
		clientTLS:          clientTLS,
		acmeHandler:        acmeHandler,
		auth:               auth,
		chNatsClientClosed: chNatsClientClosed,
		chStop:             make(chan struct{}),
		chWaitStart:        make(chan struct{}),
		chStoreLoaded:      make(chan struct{}),
		clients:            client.NewRunGroup("Server clients"),
	}, nc, err
}

// AddClient can be used to add clients to the server.
// Clients must be added before start is called. The
// Server makes sure all clients are shut down before
// shutting down the server. This makes for a cleaner
// shutdown.
func (s *Server) AddClient(client client.RunStop) {
	s.clients.Add(client)
}

// Run the server -- only returns if there is an error
func (s *Server) Run() error {
	var g run.Group

	logLS := func(_ ...any) {}

	if s.options.DebugLifecycle {
		logLS = func(m ...any) {
			log.Println(m...)
		}
	}

	o := s.options

	var err error

	// anything that needs to use the store or nats server should add to this wait group.
	// The store will wait on this before shutting down
	var storeWg sync.WaitGroup

	// ====================================
	// Nats server
	// ====================================
	auth := s.auth

	// storeDone is closed when the store has written what it held
	storeDone := make(chan struct{})

	// NewServer has already started the NATS server
	if s.natsServer != nil {
		g.Add(func() error {
			s.natsServer.WaitForShutdown()
			s.storeUnlock()
			logLS("LS: Exited: nats server")
			return fmt.Errorf("NATS server stopped")
		}, func(_ error) {
			go func() {
				storeWg.Wait()
				select {
				case <-storeDone:
				case <-time.After(10 * time.Second):
					log.Println("Timeout waiting for the store to stop")
				}
				s.natsServer.Shutdown()
				logLS("LS: Shutdown: nats server")
			}()
		})
	}

	// ====================================
	// SIOT Store
	// ====================================

	storeParams := store.Params{
		AuthToken: o.AuthToken,
		Server:    o.NatsServer,
		Nc:        s.nc,
		ID:        s.options.ID,
		JsConfig: store.JsConfig{
			MaxAge:      o.StoreMaxAge,
			Compression: o.StoreCompression,
		},
	}
	// the store can only measure its space on an embedded server
	if s.natsServer != nil {
		storeParams.StartNats = s.startNats
		storeParams.StoreUsage = storeUsage(s.natsServer)
		storeParams.DiskUsage = diskUsage(o.DataDir)
	}

	siotStore, err := store.NewStore(storeParams)

	if o.ResetStore {
		if err := siotStore.Reset(); err != nil {
			log.Fatal("Error resetting store:", err)
		}
	}

	if err != nil {
		log.Fatal("Error creating store: ", err)
	}
	close(s.chStoreLoaded)

	siotWaitCtx, siotWaitCancel := context.WithTimeout(context.Background(), time.Second*10)

	g.Add(func() error {
		defer close(storeDone)
		err := siotStore.Run()
		logLS("LS: Exited: store")
		return err
	}, func(err error) {
		// we just run in goroutine else this Stop blocking will block everything else
		go func() {
			storeWg.Wait()
			siotWaitCancel()
			siotStore.Stop(err)
			logLS("LS: Shutdown: store")
		}()
	})

	cancelTimer := make(chan struct{})
	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: metrics timeout waiting for store")
			return err
		}

		// Hack -- this needs moved to a client
		t := time.NewTimer(10 * time.Second)

		select {
		case <-t.C:
		case <-cancelTimer:
			logLS("LS: Exited: store metrics")
			return nil
		}

		rootNode, err := client.GetNodes(s.nc, "root", "all", "", false)

		if err != nil {
			logLS("LS: Exited: store metrics")
			return fmt.Errorf("error getting root id for metrics: %v", err)
		} else if len(rootNode) == 0 {
			logLS("LS: Exited: store metrics")
			return fmt.Errorf("error getting root node, no data")
		}

		err = siotStore.StartMetrics(rootNode[0].ID)
		logLS("LS: Exited: store metrics")
		return err
	}, func(err error) {
		close(cancelTimer)
		siotStore.StopMetrics(err)
		logLS("LS: Shutdown: store metrics")
	})

	// ====================================
	// Device key and credentials
	// ====================================

	key := newDeviceKey(o.DataDir)
	if err := key.load(); err != nil {
		return fmt.Errorf("error loading device key: %v", err)
	}

	cancelKey := make(chan struct{})
	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: device key timeout waiting for store")
			return err
		}

		if err := key.start(s.nc); err != nil {
			logLS("LS: Exited: device key")
			return fmt.Errorf("error starting device key: %v", err)
		}

		<-cancelKey
		key.stop()
		logLS("LS: Exited: device key")
		return nil
	}, func(_ error) {
		close(cancelKey)
		logLS("LS: Shutdown: device key")
	})

	if !o.NatsDisableServer {
		// the authorizer accepts only the shared token until the store
		// is serving, then loads the credential index and starts
		// accepting device keys
		cancelAuth := make(chan struct{})
		storeWg.Add(1)
		g.Add(func() error {
			defer storeWg.Done()
			err := siotStore.WaitStart(siotWaitCtx)
			if err != nil {
				logLS("LS: Exited: device auth timeout waiting for store")
				return err
			}

			err = auth.start(s.nc, s.natsServer, siotStore)
			if err != nil {
				logLS("LS: Exited: device auth")
				return fmt.Errorf("error starting device auth: %v", err)
			}

			logSecurityWarnings(o.AuthToken != "", siotStore.DefaultPasswordSet())

			enr := &enroller{}
			if err := enr.start(s.nc, auth); err != nil {
				logLS("LS: Exited: device auth")
				return err
			}

			<-cancelAuth
			enr.stop()
			auth.stopIndex()
			logLS("LS: Exited: device auth")
			return nil
		}, func(_ error) {
			close(cancelAuth)
			logLS("LS: Shutdown: device auth")
		})
	}

	// ====================================
	// Version reporting
	// ====================================

	cancelVersions := make(chan struct{})
	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: version reporting timeout waiting for store")
			return err
		}

		reportVersions(cancelVersions, s.nc, o.AppVersion, o.OSVersionField)

		<-cancelVersions
		logLS("LS: Exited: version reporting")
		return nil
	}, func(_ error) {
		close(cancelVersions)
		logLS("LS: Shutdown: version reporting")
	})

	// ====================================
	// Store health
	// ====================================

	cancelHealth := make(chan struct{})
	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: store health timeout waiting for store")
			return err
		}

		rootNode, err := client.GetRootNode(s.nc)
		if err != nil {
			logLS("LS: Exited: store health")
			return fmt.Errorf("error getting root node for store health: %w", err)
		}

		h := &healthMonitor{
			period: healthPeriodDefault,
			checks: []func() error{siotStore.WriteHealth, siotStore.TrimHealth},
			report: func(state string) error {
				return client.SendNodePoint(s.nc, rootNode.ID,
					data.NewPointString(data.PointTypeStoreHealth, "", state), true)
			},
		}
		if p, ok := rootNode.Points.Find(data.PointTypeStoreHealth, ""); ok {
			h.last = p.Txt()
		}
		if s.natsServer != nil {
			h.checks = append([]func() error{natsHealth(s.natsServer)}, h.checks...)
		}

		err = h.run(cancelHealth)
		logLS("LS: Exited: store health")
		return err
	}, func(_ error) {
		close(cancelHealth)
		logLS("LS: Shutdown: store health")
	})

	// ====================================
	// NATS server statistics
	// ====================================

	if s.natsServer != nil {
		statsSub, err := serveNatsStats(s.nc, s.natsServer)
		if err != nil {
			return fmt.Errorf("error serving NATS statistics: %w", err)
		}
		cancelStats := make(chan struct{})
		g.Add(func() error {
			<-cancelStats
			logLS("LS: Exited: NATS statistics")
			return nil
		}, func(_ error) {
			_ = statsSub.Unsubscribe()
			close(cancelStats)
			logLS("LS: Shutdown: NATS statistics")
		})
	}

	// ====================================
	// Build in clients manager
	// ====================================

	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: client manager timeout waiting for store")
			return err
		}

		err = s.clients.Run()
		logLS("LS: Exited: clients manager: ", err)
		return err
	}, func(err error) {
		s.clients.Stop(err)
		logLS("LS: Shutdown: clients manager")
	})

	// ====================================
	// Provisioning
	// ====================================

	cancelProvision := make(chan struct{})
	storeWg.Add(1)
	g.Add(func() error {
		defer storeWg.Done()

		if o.ProvisioningDisable {
			<-cancelProvision
			logLS("LS: Exited: provisioning (disabled)")
			return nil
		}

		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: provisioning timeout waiting for store")
			return err
		}

		p := &provisioner{nc: s.nc, dir: o.ProvisioningDir}

		err = p.watch(o.ProvisioningInterval, cancelProvision)
		logLS("LS: Exited: provisioning: ", err)
		return err
	}, func(_ error) {
		close(cancelProvision)
		logLS("LS: Shutdown: provisioning")
	})

	// ====================================
	// Embedded files
	// ====================================

	// the Svelte UI, served at /
	var uiFS fs.FS

	if o.CustomUIDir != "" {
		log.Println("Using custom UI directory:", o.CustomUIDir)
		uiFS = os.DirFS(o.CustomUIDir)
	} else if o.CustomUIFS != nil {
		uiFS = o.CustomUIFS
	} else if o.Dev {
		log.Println("SIOT HTTP Server -- using local instead of embedded files")
		uiFS = os.DirFS("./ui/build")
	} else {
		uiFS, err = fs.Sub(ui.Content, "build")
		if err != nil {
			log.Fatal("Error getting UI subtree: ", err)
		}
	}

	var listFiles func(fs.FS, string, int) error

	listFiles = func(fsys fs.FS, dir string, level int) error {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return err
		}

		prefix := "  - "
		for i := 0; i < level; i++ {
			prefix = "  " + prefix
		}

		for _, e := range entries {
			log.Printf("%v%v\n", prefix, e.Name())
			if e.IsDir() {
				subdir := path.Join(dir, e.Name())
				err := listFiles(fsys, subdir, level+1)
				if err != nil {
					return err
				}
			}
		}

		return nil
	}

	if o.UIAssetsDebug {
		log.Println("List UI assets: ")
		err := listFiles(uiFS, ".", 0)
		if err != nil {
			log.Println("Error listing UI assets:", err)
		}
	}

	// ====================================
	// HTTP API
	// ====================================
	httpAPI := api.NewServer(api.ServerArgs{
		Port:          o.HTTPPort,
		NatsWSPort:    o.NatsWSPort,
		NatsTLSConfig: s.clientTLS,
		ACMEHandler:   s.acmeHandler,
		// wrap with fs that will automatically look for and decompress gz
		// versions of files.
		UIFilesystem:       newFsDecomp(uiFS, "index.html"),
		UIDev:              o.Dev,
		Debug:              o.DebugHTTP,
		Users:              siotStore,
		AuthToken:          o.AuthToken,
		Nc:                 s.nc,
		DeviceAuth:         auth,
		DeviceAuthRequired: o.DeviceAuth == DeviceAuthRequired,
		AppVersion:         o.AppVersion,
	})

	g.Add(func() error {
		err := httpAPI.Start()
		logLS("LS: Exited: http api")
		return err
	}, func(err error) {
		httpAPI.Stop(err)
		logLS("LS: Shutdown: http api")
	})

	// Give us a way to stop the server
	// and signal to waiters we have started
	chShutdown := make(chan struct{})
	g.Add(func() error {
		err := siotStore.WaitStart(siotWaitCtx)
		if err != nil {
			logLS("LS: Exited: server stopper, timeout waiting for store")
			return err
		}

		select {
		case <-s.chStop:
			logLS("LS: Exited: stop handler")
			return ErrServerStopped
		case <-chShutdown:
			logLS("LS: Exited: stop handler")
			return nil
		}
	}, func(_ error) {
		close(chShutdown)
		logLS("LS: Shutdown: stop handler")
	})

	chRunError := make(chan error)

	go func() {
		chRunError <- g.Run()
	}()

	var retErr error

done:
	for {
		select {
		// unblock any waits
		case <-s.chWaitStart:
			// No-op, reading channel is enough to unblock wait
		case retErr = <-chRunError:
			break done
		}
	}

	s.nc.Close()

	return retErr
}

// Stop server
func (s *Server) Stop(_ error) {
	close(s.chStop)
}

// WaitLoad waits for the store to load its current values. The time that
// takes depends on the size of the store, and on the first start after an
// upgrade that changes how the store is laid out it can be minutes, so a
// caller that limits how long start-up may take starts counting after this.
func (s *Server) WaitLoad(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return errors.New("store load canceled")
	case <-s.chStoreLoaded:
		return nil
	}
}

// WaitStart waits for server to start. Clients should wait for this
// to complete before trying to fetch nodes, etc.
func (s *Server) WaitStart(ctx context.Context) error {
	waitDone := make(chan struct{})

	go func() {
		// the following will block until the main store select
		// loop starts
		s.chWaitStart <- struct{}{}
		close(waitDone)
	}()

	select {
	case <-ctx.Done():
		return errors.New("store wait timeout or canceled")
	case <-waitDone:
		// all is well
		return nil
	}

}

// natsWSPort returns the port a running NATS server's WebSocket listener is
// on.
func natsWSPort(ns *server.Server) (int, error) {
	ports := ns.PortsInfo(10 * time.Second)
	if ports == nil || len(ports.WebSocket) == 0 {
		return 0, errors.New("NATS WebSocket listener did not start")
	}
	u, err := url.Parse(ports.WebSocket[0])
	if err != nil {
		return 0, fmt.Errorf("error parsing NATS WebSocket address: %w", err)
	}
	return strconv.Atoi(u.Port())
}

// logSecurityWarnings says at start-up what an operator should change before
// the instance is reachable from other networks. Neither stops the instance:
// it is meant to start with no configuration on a bench or a closed network.
func logSecurityWarnings(authTokenSet, defaultPassword bool) {
	if !authTokenSet {
		log.Println("WARNING: no auth token is set (SIOT_AUTH_TOKEN), so NATS, MQTT, and WebSocket connections are accepted without credentials. Set one before this instance is reachable from other networks.")
	}

	switch {
	case defaultPassword && authTokenSet:
		log.Printf("WARNING: the %q account still has the default password. Sign-in with it is refused while an auth token is set; set a new password for this account.",
			data.DefaultUserEmail)
	case defaultPassword:
		log.Printf("WARNING: the %q account still has the default password. Change it before this instance is reachable from other networks.",
			data.DefaultUserEmail)
	}
}
