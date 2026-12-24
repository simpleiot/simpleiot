package server

import (
	"flag"
	"fmt"
	"log"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/simpleiot/simpleiot/assets/files"
	"github.com/simpleiot/simpleiot/store"
	"github.com/simpleiot/simpleiot/system"
)

// DefaultNatsPort is the NATS client port when SIOT_NATS_PORT is not set.
// The HTTP and monitoring ports follow it (see Args).
const DefaultNatsPort = 4222

// natsPortEnv returns SIOT_NATS_PORT, or DefaultNatsPort when it is not set.
func natsPortEnv() (int, error) {
	v := os.Getenv("SIOT_NATS_PORT")
	if v == "" {
		return DefaultNatsPort, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("error parsing SIOT_NATS_PORT: %w", err)
	}
	return n, nil
}

// DefaultNatsServer is the address of the NATS server on this host, on the
// port SIOT_NATS_PORT selects.
func DefaultNatsServer() string {
	port, err := natsPortEnv()
	if err != nil {
		port = DefaultNatsPort
	}
	return fmt.Sprintf("nats://127.0.0.1:%v", port)
}

// Args parses common SIOT command line options
func Args(args []string, flags *flag.FlagSet) (Options, error) {
	defaultNatsServer := DefaultNatsServer()

	// =============================================
	// Command line options
	// =============================================
	if flags == nil {
		flags = flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	}

	// configuration options
	flagDebugHTTP := flags.Bool("debugHttp", false, "dump http requests")
	// SIOT_DEBUG_LIFECYCLE turns this on as well, which is how it is reached
	// on an installed service that runs siot without arguments
	flagDebugLifecycle := flags.Bool("debugLifecycle", false, "debug program lifecycle")
	flagNatsServer := flags.String("natsServer", defaultNatsServer, "NATS Server")
	flagNatsDisableServer := flags.Bool("natsDisableServer", false, "disable NATS server (if you want to run NATS separately)")
	flagStore := flags.String("store", "siot.sqlite", "store file, default siot.sqlite")
	flagResetStore := flags.Bool("resetStore", false, "permanently wipe data in store at start-up")
	flagAuthToken := flags.String("token", "", "auth token")
	flagDeviceAuth := flags.String("deviceAuth", "",
		"'optional' (default) accepts the shared token from anywhere; 'required' accepts it only from this host, so remote devices need a credential")
	flagSyslog := flags.Bool("syslog", false, "log to syslog instead of stdout")
	flagDev := flags.Bool("dev", false, "run server in development mode")
	flagCustomUIDir := flags.String("customUIDir", "", "serve the web UI from this directory instead of the embedded build")
	flagUIAssetsDebug := flags.Bool("UIAssetsDebug", false, "Dump asset files for debugging")
	flagProvisioningDir := flags.String("provisioningDir", "",
		"directory of YAML files to apply at start-up and when they change (default <SIOT_DATA>/provisioning if it exists)")
	flagStoreMaxAge := flags.String("storeMaxAge", "",
		"how long the store keeps history: days such as '90d', a Go duration, or 'unlimited'; empty uses the default of 365d. Current values are always kept")
	flagStoreCompression := flags.String("storeCompression", "",
		"store file compression ('s2' or 'none'); empty uses the default of s2")
	flagStoreSyncInterval := flags.String("storeSyncInterval", "",
		"JetStream file sync interval (Go duration, or 'always' to fsync every write); empty uses the NATS default of 2m")

	if err := flags.Parse(args); err != nil {
		return Options{}, err
	}

	// =============================================
	// General Setup
	// =============================================

	// set up local database
	dataDir := os.Getenv("SIOT_DATA")
	if dataDir == "" {
		dataDir = "./"
	}

	// populate files in file system
	err := files.UpdateFiles(dataDir)

	if err != nil {
		log.Println("Error updating files:", err)
		os.Exit(-1)
	}

	storeFilePath := path.Join(dataDir, *flagStore)

	// =============================================
	// NATS stuff
	// =============================================

	// every port follows the NATS port unless it is set on its own, so
	// SIOT_NATS_PORT alone moves a second instance off the defaults
	natsPort, err := natsPortEnv()
	if err != nil {
		log.Println(err)
		os.Exit(-1)
	}

	// monitoring always binds to loopback, since it has no authentication;
	// zero turns it off
	natsMonitorPort := natsPort + 2

	if v := os.Getenv("SIOT_NATS_MONITOR_PORT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			log.Println("Error parsing SIOT_NATS_MONITOR_PORT:", err)
			os.Exit(-1)
		}
		natsMonitorPort = n
	}

	var natsWSOrigins []string
	for _, o := range strings.Split(os.Getenv("SIOT_NATS_WS_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			natsWSOrigins = append(natsWSOrigins, o)
		}
	}

	natsMQTTPort := 0
	natsMQTTPortE := os.Getenv("SIOT_NATS_MQTT_PORT")
	if natsMQTTPortE != "" {
		n, err := strconv.Atoi(natsMQTTPortE)
		if err != nil {
			log.Println("Error parsing SIOT_NATS_MQTT_PORT:", err)
			os.Exit(-1)
		}
		natsMQTTPort = n
	}

	natsServer := *flagNatsServer
	// only consider env if command line option is something different
	// that default
	if natsServer == defaultNatsServer {
		natsServerE := os.Getenv("SIOT_NATS_SERVER")
		if natsServerE != "" {
			natsServer = natsServerE
		}
	}

	natsTLSCert := os.Getenv("SIOT_NATS_TLS_CERT")
	natsTLSKey := os.Getenv("SIOT_NATS_TLS_KEY")
	natsTLSDir := os.Getenv("SIOT_NATS_TLS_DIR")
	natsTLSDomain := os.Getenv("SIOT_NATS_TLS_DOMAIN")
	natsTLSEmail := os.Getenv("SIOT_NATS_TLS_EMAIL")
	natsTLSCA := os.Getenv("SIOT_NATS_TLS_CA")
	natsTLSTimeoutS := os.Getenv("SIOT_NATS_TLS_TIMEOUT")

	natsTLSTimeout := 0.5

	if natsTLSTimeoutS != "" {
		natsTLSTimeout, err = strconv.ParseFloat(natsTLSTimeoutS, 64)
		if err != nil {
			log.Println("Error parsing nats TLS timeout:", err)
			os.Exit(-1)
		}
	}

	authToken := os.Getenv("SIOT_AUTH_TOKEN")
	if *flagAuthToken != "" {
		authToken = *flagAuthToken
	}

	deviceAuth := *flagDeviceAuth
	if deviceAuth == "" {
		deviceAuth = os.Getenv("SIOT_DEVICE_AUTH")
	}

	switch deviceAuth {
	case "", DeviceAuthOptional, DeviceAuthRequired:
	default:
		log.Printf("Error parsing device auth %q: expected %q or %q",
			deviceAuth, DeviceAuthOptional, DeviceAuthRequired)
		os.Exit(-1)
	}

	if *flagSyslog {
		err := system.EnableSyslog()
		if err != nil {
			log.Println("Error enabling syslog:", err)
		}
	}

	// finally, start web server
	port := os.Getenv("SIOT_HTTP_PORT")
	if port == "" {
		port = strconv.Itoa(natsPort + 1)
	}

	osVersionField := os.Getenv("OS_VERSION_FIELD")
	if osVersionField == "" {
		osVersionField = "VERSION"
	}

	// set up particle connection if configured
	// todo -- move this to a node
	particleAPIKey := os.Getenv("SIOT_PARTICLE_API_KEY")

	// =============================================
	// Provisioning
	// =============================================

	provisioningDir := *flagProvisioningDir

	if provisioningDir == "" {
		provisioningDir = os.Getenv("SIOT_PROVISIONING_DIR")
	}

	if provisioningDir == "" {
		// an image that ships the directory is provisioned without having to
		// say so; one that does not is unaffected
		d := path.Join(dataDir, "provisioning")
		if info, err := os.Stat(d); err == nil && info.IsDir() {
			provisioningDir = d
		}
	}

	if provisioningDir != "" {
		log.Println("Provisioning from:", provisioningDir)
	}

	var provisioningInterval time.Duration

	if v := os.Getenv("SIOT_PROVISIONING_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			log.Println("Error parsing SIOT_PROVISIONING_INTERVAL:", err)
			os.Exit(-1)
		}

		provisioningInterval = d
	}

	// =============================================
	// Store retention and durability
	// =============================================

	storeMaxAgeS := *flagStoreMaxAge
	if storeMaxAgeS == "" {
		storeMaxAgeS = os.Getenv("SIOT_STORE_MAX_AGE")
	}
	storeMaxAge, err := ParseStoreAge(storeMaxAgeS)
	if err != nil {
		log.Println("Error parsing the store's maximum age:", err)
		os.Exit(-1)
	}

	storeCompression := *flagStoreCompression
	if storeCompression == "" {
		storeCompression = os.Getenv("SIOT_STORE_COMPRESSION")
	}

	switch storeCompression {
	case "", store.CompressionS2, store.CompressionNone:
	default:
		log.Printf("Error parsing store compression %q: expected %q or %q",
			storeCompression, store.CompressionS2, store.CompressionNone)
		os.Exit(-1)
	}

	storeSyncIntervalS := *flagStoreSyncInterval
	if storeSyncIntervalS == "" {
		storeSyncIntervalS = os.Getenv("SIOT_STORE_SYNC_INTERVAL")
	}

	var storeSyncInterval time.Duration
	storeSyncAlways := false

	switch storeSyncIntervalS {
	case "":
	case "always":
		storeSyncAlways = true
	default:
		storeSyncInterval, err = time.ParseDuration(storeSyncIntervalS)
		if err != nil {
			log.Println("Error parsing store sync interval:", err)
			os.Exit(-1)
		}
	}

	// TODO, convert this to builder pattern
	o := Options{
		StoreFile:         storeFilePath,
		DataDir:           dataDir,
		ResetStore:        *flagResetStore,
		HTTPPort:          port,
		DebugHTTP:         *flagDebugHTTP,
		DebugLifecycle:    *flagDebugLifecycle || os.Getenv("SIOT_DEBUG_LIFECYCLE") != "",
		NatsServer:        natsServer,
		NatsDisableServer: *flagNatsDisableServer,
		NatsPort:          natsPort,
		NatsMonitorPort:   natsMonitorPort,
		NatsWSOrigins:     natsWSOrigins,
		NatsMQTTPort:      natsMQTTPort,
		NatsTLSCert:       natsTLSCert,
		NatsTLSKey:        natsTLSKey,
		NatsTLSDir:        natsTLSDir,
		NatsTLSDomain:     natsTLSDomain,
		NatsTLSEmail:      natsTLSEmail,
		NatsTLSCA:         natsTLSCA,
		NatsTLSTimeout:    natsTLSTimeout,
		AuthToken:         authToken,
		DeviceAuth:        deviceAuth,
		ParticleAPIKey:    particleAPIKey,
		OSVersionField:    osVersionField,
		Dev:               *flagDev,
		CustomUIDir:       *flagCustomUIDir,
		UIAssetsDebug:     *flagUIAssetsDebug,

		ProvisioningDir:      provisioningDir,
		ProvisioningInterval: provisioningInterval,

		StoreMaxAge:       storeMaxAge,
		StoreCompression:  storeCompression,
		StoreSyncInterval: storeSyncInterval,
		StoreSyncAlways:   storeSyncAlways,
	}

	return o, nil

}

// shortestStoreAge is the shortest history age the store accepts. It is also
// the shortest the store sets when it is short of space.
const shortestStoreAge = time.Hour

// ParseStoreAge reads how long the store keeps history: a number of days
// such as "90d", a Go duration such as "36h", or "unlimited". Empty is 0,
// which selects the default, and unlimited is negative.
func ParseStoreAge(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "":
		return 0, nil
	case "unlimited":
		return -1, nil
	}

	var age time.Duration
	if days, ok := strings.CutSuffix(v, "d"); ok {
		n, err := strconv.ParseFloat(days, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a number of days", v)
		}
		age = time.Duration(n * float64(24*time.Hour))
	} else {
		var err error
		age, err = time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("%q is not days such as 90d, a duration such as 36h, or unlimited", v)
		}
	}

	if age < shortestStoreAge {
		return 0, fmt.Errorf("%q is shorter than %v", v, shortestStoreAge)
	}
	return age, nil
}
