package client

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strconv"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/kjx98/crc16"
	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/test"
	"go.bug.st/serial"
)

// serialMaxMessageLength is the largest maxMessageLength a serial node
// accepts, in bytes. The value sizes the read buffer, so it is capped rather
// than taken from the point as is.
const serialMaxMessageLength = 64 * 1024

// serialConfigTypes are the point types that configure the serial client
// itself. An MCU sends points about what it measures; a point of one of
// these types arriving from the wire is dropped so the far end cannot
// rewrite how it is talked to, or, with syncParent, the parent node's
// configuration.
var serialConfigTypes = map[string]bool{
	data.PointTypeDescription:      true,
	data.PointTypePort:             true,
	data.PointTypeBaud:             true,
	data.PointTypeProtocol:         true,
	data.PointTypeTimeout:          true,
	data.PointTypeLogConsole:       true,
	data.PointTypeMaxMessageLength: true,
	data.PointTypeHRDest:           true,
	data.PointTypeSyncParent:       true,
	data.PointTypeDebug:            true,
	data.PointTypeDisabled:         true,
	data.PointTypeDownload:         true,
	data.PointTypeFirmwarePath:     true,
	data.PointTypeFwAutoApply:      true,
	data.PointTypeFwAttemptHash:    true,
}

// dropSerialConfigPoints returns the points from the wire that are not
// serial client configuration.
func dropSerialConfigPoints(pts data.Points) data.Points {
	kept := pts[:0]
	for _, p := range pts {
		if serialConfigTypes[p.Type] {
			log.Printf("Serial: dropping %v point sent by the MCU", p.Type)
			continue
		}
		kept = append(kept, p)
	}
	return kept
}

// SerialDev represents a serial (MCU) config
type SerialDev struct {
	ID          string `node:"id"`
	Parent      string `node:"parent"`
	Description string `point:"description"`
	Port        string `point:"port"`
	Baud        string `point:"baud"`
	// Protocol selects the wire format: "binary" (default, COBS framed) or
	// "shell" (Zephyr console shell, ASCII lines).
	Protocol string `point:"protocol"`
	// Timeout is the seconds without any traffic before the shell protocol
	// declares the link disconnected. 0 means defaultShellTimeout.
	Timeout int `point:"timeout"`
	// LogConsole mirrors every line received from the MCU to the server log.
	// Shell protocol only.
	LogConsole        bool   `point:"logConsole"`
	MaxMessageLength  int    `point:"maxMessageLength" record:"config"`
	HRDestNode        string `point:"hrDest"`
	SyncParent        bool   `point:"syncParent"`
	Debug             int    `point:"debug"`
	Disabled          bool   `point:"disabled"`
	Error             string `point:"error"`
	Log               string `point:"log"`
	Rx                int    `point:"rx"`
	RxReset           bool   `point:"rxReset" record:"config"`
	Tx                int    `point:"tx"`
	TxReset           bool   `point:"txReset" record:"config"`
	HrRx              int64  `point:"hrRx"`
	HrRxReset         bool   `point:"hrRxReset" record:"config"`
	Uptime            int    `point:"uptime"`
	ErrorCount        int    `point:"errorCount"`
	ErrorCountReset   bool   `point:"errorCountReset" record:"config"`
	ErrorCountHR      int    `point:"errorCountHR"`
	ErrorCountResetHR bool   `point:"errorCountResetHR" record:"config"`
	Rate              bool   `point:"rate"`
	RateHR            bool   `point:"rate"`
	Connected         bool   `point:"connected"`
	Download          string `point:"download" record:"config"`
	Progress          int    `point:"progress"`
	// FirmwarePath names a signed MCUboot image to install on the MCU.
	// Shell protocol only; empty turns the feature off.
	FirmwarePath string `point:"firmwarePath"`
	// FwAutoApply applies a newly staged image right away instead of
	// waiting for the MCU's own schedule. Applying shuts the OS down; the
	// MCU installs the image and powers the system back on.
	FwAutoApply bool `point:"fwAutoApply"`
	// FwAttemptHash is the hash (hex) of the last image staged on the MCU.
	// An image with this hash that the MCU did not keep is not uploaded
	// again, across restarts.
	FwAttemptHash string `point:"fwAttemptHash" record:"config"`
	Files         []File `child:"file"`
}

type sendData struct {
	seq     byte
	ack     bool
	subject string
	points  data.Points
}

// SerialDevClient is a SIOT client used to manage serial devices
type SerialDevClient struct {
	nc                  *nats.Conn
	config              SerialDev
	stop                chan struct{}
	newPoints           chan NewPoints
	newEdgePoints       chan NewPoints
	wrSeq               byte // convention is we increment this right before sending a packet
	lastSendStats       time.Time
	natsSubSerialPoints string
	natsSubHRUp         string
	parentSubscription  *nats.Subscription
	ratePointCount      int
	ratePointCountHR    int
	rateLastSend        time.Time
	port                serialPort
	sendPointsCh        chan sendData
	// echoCache records points written to the MCU in shell mode so the
	// echo the MCU sends back can be recognized and dropped.
	echoCache map[echoKey]echoEntry
	// lastRx is when we last received anything from the MCU, used by the
	// shell mode connection watchdog.
	lastRx time.Time
	// lastConnectedSend is when the connected point was last published, used
	// to pace the shell mode re-assert.
	lastConnectedSend time.Time
	// fw is the MCU firmware update state, shell protocol only.
	fw fwUpdate
}

// serialPort is the framing layer between the raw port and the client. Read
// returns exactly one message per call: a COBS frame for the binary protocol,
// or one console line for the shell protocol.
type serialPort interface {
	io.ReadWriteCloser
	SetDebug(int)
}

// shell returns true if this client is configured for the Zephyr shell
// protocol. An empty Protocol means binary, so existing nodes are unaffected.
func (sd *SerialDevClient) shell() bool {
	return sd.config.Protocol == data.PointValueProtocolShell
}

// setConnected publishes the link state and records what was published.
//
// The local flag is only updated once the publish succeeds. It mirrors what
// the rest of the system has been told, so a send that fails leaves the
// caller's condition true and the next attempt retries. Updating it first
// would make a single lost point permanent: the state is only published on a
// change, so nothing would ever correct it.
func (sd *SerialDevClient) setConnected(connected bool) {
	v := 0.0
	if connected {
		v = 1
	}

	err := SendSamples(sd.nc, sd.config.ID, sd.config,
		data.Points{data.NewPointFloat(data.PointTypeConnected, "", v)}, false)
	if err != nil {
		log.Println("Error sending connected point:", err)
		return
	}

	sd.config.Connected = connected
	sd.lastConnectedSend = time.Now()
}

// NewSerialDevClient ...
func NewSerialDevClient(nc *nats.Conn, config SerialDev) Client {
	ret := &SerialDevClient{
		nc:            nc,
		config:        config,
		stop:          make(chan struct{}),
		newPoints:     make(chan NewPoints),
		newEdgePoints: make(chan NewPoints),
		sendPointsCh:  make(chan sendData),
		fw:            newFwUpdate(),
	}

	ret.populateNatsSubjects()

	return ret
}

// setError writes the node's error point when it changes
func (sd *SerialDevClient) setError(errS string) {
	if sd.config.Error == errS {
		return
	}

	p := data.NewPointString(data.PointTypeError, "", errS)
	if err := SendSamples(sd.nc, sd.config.ID, sd.config, data.Points{p}, false); err != nil {
		log.Println("Serial: error sending error point:", err)
		return
	}

	sd.config.Error = errS
}

func (sd *SerialDevClient) populateNatsSubjects() {
	phrup := fmt.Sprintf("phrup.%v.%v", sd.config.Parent, sd.config.ID)
	if sd.config.HRDestNode != "" {
		// the destination comes from a point, and the client publishes
		// with full access, so it may only reach what is under its
		// parent. A refused destination leaves the subject empty and
		// high rate data is dropped until it is fixed.
		err := checkWriteTarget(sd.nc, sd.config.ID, sd.config.Parent, sd.config.HRDestNode)
		if err != nil {
			log.Printf("Serial %v: high rate destination refused: %v", sd.config.Description, err)
			sd.setError("high rate destination refused: " + err.Error())
			phrup = ""
		} else {
			phrup = fmt.Sprintf("phrup.%v.%v", sd.config.HRDestNode, sd.config.ID)
			sd.setError("")
		}
	} else {
		sd.setError("")
	}
	sd.natsSubHRUp = phrup

	if sd.parentSubscription != nil {
		err := sd.parentSubscription.Unsubscribe()
		if err != nil {
			log.Println("Serial: error unsubscribing from parent sub:", err)
		}
		sd.parentSubscription = nil
	}

	if sd.config.SyncParent {
		sd.natsSubSerialPoints = SubjectNodePoints(sd.config.Parent)
		var err error
		// Copy some config to avoid race conditions
		serialID := sd.config.ID
		debug := sd.config.Debug
		sd.parentSubscription, err = sd.nc.Subscribe(sd.natsSubSerialPoints+".>", func(msg *nats.Msg) {
			points, err := data.DecodePoints(msg.Data)
			if err != nil {
				log.Println("Error decoding points in serial parent:", err)
				return
			}

			// only send points whose origin is not the serial node ID as those are just
			// getting echo'd back
			var pointsToSend data.Points

			for _, p := range points {
				if p.Origin != serialID {
					pointsToSend = append(pointsToSend, p)
				}
			}

			if len(pointsToSend) > 0 {
				if sd.port == nil {
					if debug >= 4 {
						log.Printf("Serial port closed; points not sent: %v", pointsToSend)
					}
					return
				}
				sd.sendPointsCh <- sendData{points: pointsToSend}
			}
		})
		if err != nil {
			log.Println("Error subscribing to serial parent:", err)
		}
	} else {
		sd.natsSubSerialPoints = SubjectNodePoints(sd.config.ID)
	}
}

// if seq == 0, then sd.wrSeq is used
func (sd *SerialDevClient) sendPointsToDevice(seq byte, ack bool, sub string, pts data.Points) error {
	if seq == 0 {
		seq = sd.wrSeq
	}

	if sub == "" {
		sub = "proto"
	}

	d, err := SerialEncode(seq, sub, pts)
	if err != nil {
		return fmt.Errorf("error encoding points to send to MCU: %w", err)
	}

	if sd.config.Debug >= 4 {
		if len(pts) > 0 {
			log.Printf("SER TX (%v) seq:%v sub:%v :\n%v", sd.config.Description, seq, sub, pts)
		} else {
			log.Printf("SER TX (%v) seq:%v sub:%v\n", sd.config.Description, seq, sub)
		}
	}

	if sd.port != nil {
		_, err = sd.port.Write(d)
		if err != nil {
			return fmt.Errorf("error writing data to port: %w", err)
		}

		sd.config.Tx++
		err = SendSamples(sd.nc, sd.config.ID, sd.config,
			data.Points{data.NewPointFloat(data.PointTypeTx, "", float64(sd.config.Tx))},
			false)

		if err != nil {
			return fmt.Errorf("error sending Serial tx stats: %w", err)
		}
	}

	if !ack {
		_ = ack
		// TODO: we need to check for response and implement retries
		// yet.
	}

	return nil
}

// publishReadResults sends points decoded from the MCU upstream, along with
// the periodic rx/rate statistics. Shared by both protocols: everything from
// here on is independent of how the bytes were framed.
func (sd *SerialDevClient) publishReadResults(points, adminPoints data.Points) {
	if time.Since(sd.lastSendStats) > time.Second*5 {
		adminPoints = append(adminPoints,
			data.Points{
				data.NewPointFloat(data.PointTypeRx, "", float64(sd.config.Rx)),
				data.NewPointFloat(data.PointTypeHrRx, "", float64(sd.config.HrRx)),
			}...)
		sd.lastSendStats = time.Now()
	}

	if time.Since(sd.rateLastSend) > time.Second {
		now := time.Now()
		elapsedSec := now.Sub(sd.rateLastSend).Seconds()
		rate := float64(sd.ratePointCount) / elapsedSec
		rateHR := float64(sd.ratePointCountHR) / elapsedSec
		adminPoints = append(adminPoints,
			data.NewPointFloat(data.PointTypeRate, "", rate),
			data.NewPointFloat(data.PointTypeRateHR, "", rateHR),
		)
		sd.rateLastSend = now
		sd.ratePointCount = 0
		sd.ratePointCountHR = 0
	}

	if sd.config.SyncParent {
		// add serial ID to origin for all points we send to the parent
		for i := range points {
			points[i].Origin = sd.config.ID
		}
	}

	if len(points) > 0 {
		err := sendPoints(sd.nc, sd.natsSubSerialPoints, points, false, samplePolicy)
		if err != nil {
			log.Println("Error sending points received from MCU:", err)
		}
	}

	if len(adminPoints) > 0 {
		err := SendSamples(sd.nc, sd.config.ID, sd.config, adminPoints, false)
		if err != nil {
			log.Println("Error sending admin points:", err)
		}
	}
}

type downloadState struct {
	name         string
	fileBuf      *bytes.Buffer
	packet       *bytes.Buffer
	seq          byte
	currentBlock int
}

// Run the main logic for this client and blocks until stopped
func (sd *SerialDevClient) Run() error {
	log.Println("Starting serial client:", sd.config.Description)

	// -1 indicates nothing is downloading right now
	dlTimeout := time.NewTicker(10 * time.Second)
	dlTimeout.Stop()

	if sd.config.Connected {
		sd.setConnected(false)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return fmt.Errorf("error creating a new fsnotify watcher: %w", err)

	}
	defer watcher.Close()

	if sd.config.Port != "" {
		err := watcher.Add(filepath.Dir(sd.config.Port))
		if err != nil {
			log.Println("Error adding watcher for:", sd.config.Port)
		}
	}

	// the image file arrives with an OS update, so watch its directory
	// rather than the file, which may not exist yet
	if sd.config.FirmwarePath != "" {
		err := watcher.Add(filepath.Dir(sd.config.FirmwarePath))
		if err != nil {
			log.Println("Error adding watcher for:", sd.config.FirmwarePath)
		}
	}
	defer sd.fw.check.Stop()
	defer sd.fw.timeout.Stop()

	checkPortDur := time.Second * 10
	timerCheckPort := time.NewTimer(checkPortDur)

	// Shell mode watchdog: the port staying open says nothing about whether
	// the MCU is alive, so track when we last heard anything.
	shellWatchdog := time.NewTicker(time.Second * 5)
	defer shellWatchdog.Stop()

	serialReadData := make(chan []byte)
	listenerClosed := make(chan struct{})
	listenerSerialErr := make(chan struct{})

	dlState := downloadState{}

	dlFileStop := func() {
		dlState.name = ""
		_ = SendNodePoint(sd.nc, sd.config.ID, data.Point{Type: data.PointTypeDownload}, true)
	}

	dlFileSend := func() {
		if dlState.name == "" {
			log.Println("File download error, no file queued")
			return
		}

		// packet format
		// sequence (1 byte)
		// subject (16 bytes, always file)
		// filename (16 bytes)
		// block index (4 bytes)
		// data
		// crc (2 bytes)

		// we save off packet in struct so we can resend on retries
		dlState.packet = &bytes.Buffer{}

		sd.wrSeq++
		dlState.seq = sd.wrSeq
		err := dlState.packet.WriteByte(sd.wrSeq)
		if err != nil {
			log.Println("Error writing seq to file packet: ", err)
			dlFileStop()
			return
		}

		// subject is always file
		f := make([]byte, 16)
		copy(f, []byte("file"))
		_, err = dlState.packet.Write(f)
		if err != nil {
			log.Println("Error writing file to file packet: ", err)
			dlFileStop()
			return
		}

		n := make([]byte, 16)
		copy(n, []byte(dlState.name))
		_, err = dlState.packet.Write(n)
		if err != nil {
			log.Println("Error writing filename to file packet: ", err)
			dlFileStop()
			return
		}

		if dlState.fileBuf.Len() <= 0 {
			dlState.currentBlock = -1
		}

		// copy block number
		b := make([]byte, 4)
		binary.LittleEndian.PutUint32(b, uint32(dlState.currentBlock))
		_, err = dlState.packet.Write(b)
		if err != nil {
			log.Println("Error writing block number to packet: ", err)
			dlFileStop()
			return
		}

		// copy payload
		_, err = io.CopyN(dlState.packet, dlState.fileBuf, 400)
		if err != nil {
			if err != io.EOF {
				log.Println("Error copying file packet content: ", err)
				dlFileStop()
				return
			}
		}

		crc := crc16.ChecksumCCITT(dlState.packet.Bytes())
		_ = binary.Write(dlState.packet, binary.LittleEndian, crc)

		if sd.config.Debug >= 4 {
			log.Printf("SER TX file seq:%v name:%v block:%v len:%v", sd.wrSeq, dlState.name, dlState.currentBlock, dlState.packet.Len())
		}

		if sd.port != nil {
			// _, err = io.Copy(sd.port, dlState.packet)
			_, err = sd.port.Write(dlState.packet.Bytes())

			if err != nil {
				log.Println("Error writing file to cobs wrapper: ", err)
				return
			}
		}
	}

	// dlRetry := func() {

	// }

	dlFileStart := func(name string) {
		if dlState.name != "" {
			log.Println("Error, file download already in progress")
			return
		}

		if len(name) > 16 {
			log.Println("file name is too long: ", name)
			return
		}

		// see if we can find the file
		for _, f := range sd.config.Files {
			if f.Name == name {
				d, err := f.GetContents()
				if err != nil {
					log.Println("Error decoding file: ", err)
					continue
				}
				dlState.fileBuf = bytes.NewBuffer(d)
				dlState.name = name
				dlState.currentBlock = 0

				dlFileSend()
				return
			}
		}

		log.Println("Error could not find file: ", name)
	}

	closePort := func() {
		if sd.port != nil {
			log.Println("Closing serial port:", sd.config.Description)
			sd.port.Close()
		}
		sd.port = nil

		sd.fwLinkDown()
		sd.setConnected(false)
	}

	if sd.config.Download != "" {
		_ = SendNodePoint(sd.nc, sd.config.ID, data.Point{Type: data.PointTypeDownload}, true)
	}

	listener := func(port io.ReadWriteCloser, maxMessageLen int) {
		errCount := 0
		for {
			buf := make([]byte, maxMessageLen)
			c, err := port.Read(buf)
			if err != nil {
				// We closed the port ourselves, so there is nothing to
				// report and nothing left to read. Returning is what ends
				// this goroutine: a closed port fails every Read
				// immediately, so carrying on would spin on the error
				// forever, once per close, for the life of the process.
				// Reopening is the main loop's job.
				if err == io.EOF || err.Error() == "Port has been closed" {
					return
				}

				log.Printf("Error reading port %v: %v\n", sd.config.Description, err)

				listenerSerialErr <- struct{}{}

				// we don't want to reset the port on every COBS
				// decode error, so accumulate a few before we do this
				if err == ErrCobsDecodeError ||
					err == ErrCobsTooMuchData {
					errCount++
					if errCount < 10000000 {
						continue
					}
				}

				listenerClosed <- struct{}{}
				return
			}
			if c <= 0 {
				continue
			}

			errCount = 0

			buf = buf[0:c]
			serialReadData <- buf
		}
	}

	openPort := func() {
		// the length sizes a buffer on every read, so a stored point
		// cannot be allowed to make it arbitrarily large
		if sd.config.MaxMessageLength <= 0 || sd.config.MaxMessageLength > serialMaxMessageLength {
			l := 1024
			if sd.config.MaxMessageLength > serialMaxMessageLength {
				l = serialMaxMessageLength
			}
			sd.config.MaxMessageLength = l
			err := SendSamples(sd.nc, sd.config.ID, sd.config,
				data.Points{data.NewPointFloat(data.PointTypeMaxMessageLength, "", float64(l))}, true)
			if err != nil {
				log.Println("Error sending max message len message:", err)
			}
		}

		// make sure port is closed before we try to (re)open it
		closePort()

		if sd.config.Disabled {
			closePort()
			timerCheckPort.Stop()
			return
		}

		var io io.ReadWriteCloser

		if sd.config.Port == "serialfifo" {
			// we are in test mode and using unix fifos instead of
			// real serial ports. The fifo must already by started
			// by the test harness
			var err error
			io, err = test.NewFifoB(sd.config.Port)
			if err != nil {
				log.Println("SerialDevClient: error opening fifo:", err)
				return
			}
		} else {
			if sd.config.Port == "" || sd.config.Baud == "" {
				log.Printf("Serial port %v not configured\n", sd.config.Description)
				timerCheckPort.Reset(checkPortDur)
				return
			}

			baud, err := strconv.Atoi(sd.config.Baud)

			if err != nil {
				log.Printf("Serial port %v invalid baud\n", sd.config.Description)
				timerCheckPort.Reset(checkPortDur)
				return
			}

			mode := &serial.Mode{
				BaudRate: baud,
			}

			sp, err := serial.Open(sd.config.Port, mode)
			if err != nil {
				log.Printf("Error opening serial port %v: %v", sd.config.Description,
					err)
				timerCheckPort.Reset(checkPortDur)
				return
			}

			time.Sleep(time.Millisecond)
			err = sp.SetDTR(false)
			if err != nil {
				log.Printf("Error clearing serial port DTR: %v\n", err)
			}

			time.Sleep(time.Millisecond * 100)
			err = sp.SetDTR(true)
			if err != nil {
				log.Printf("Error setting serial port DTR: %v\n", err)
			}

			io = sp
		}

		if sd.shell() {
			sd.port = NewLineWrapper(io, sd.config.MaxMessageLength)
		} else {
			sd.port = NewCobsWrapper(io, sd.config.MaxMessageLength)
		}
		sd.port.SetDebug(sd.config.Debug)
		timerCheckPort.Stop()

		log.Println("Serial port opened:", sd.config.Description)

		go listener(sd.port, sd.config.MaxMessageLength)

		if sd.shell() {
			// The shell protocol has no time sync packet, and being able to
			// open the port says nothing about whether anything is alive on
			// the other end. connected is set when the first line arrives.
			sd.echoCache = map[echoKey]echoEntry{}
			sd.lastRx = time.Time{}
			sd.sendShellHandshake()
			return
		}

		p := data.Points{{
			Time: time.Now(),
			Type: data.PointTypeTimeSync,
		}}

		sd.setConnected(true)

		sd.wrSeq++
		err = sd.sendPointsToDevice(sd.wrSeq, false, "", p)
		if err != nil {
			log.Println("Error sending time sync point to device: %w", err)
		}
	}

	openPort()

exitSerialClient:

	for {
		select {
		case <-sd.stop:
			break exitSerialClient
		case <-timerCheckPort.C:
			openPort()
		case <-shellWatchdog.C:
			if !sd.shell() || sd.port == nil {
				break
			}

			sd.expireEchoCache()

			// lastRx is zero until the first line arrives, so a board that
			// never says anything is reported disconnected rather than
			// staying optimistically connected from the port open.
			silent := time.Since(sd.lastRx)
			if sd.lastRx.IsZero() {
				silent = sd.shellTimeout() + time.Second
			}

			connected := silent <= sd.shellTimeout()

			switch {
			case connected != sd.config.Connected:
				if !connected {
					log.Printf("Serial %v: no data for %v, marking disconnected",
						sd.config.Description, silent.Round(time.Second))
					sd.fwLinkDown()
				}
				sd.setConnected(connected)

			case time.Since(sd.lastConnectedSend) > shellConnectedReassert:
				// The state is normally published only when it changes, so a
				// point that is lost or overwritten downstream would leave the
				// reported state wrong for as long as the link stays the way
				// it is. Republishing on a slow cadence lets it converge.
				sd.setConnected(connected)
			}
		case <-listenerClosed:
			closePort()
			timerCheckPort.Reset(checkPortDur)
		case <-listenerSerialErr:
			sd.config.ErrorCount++
			points := []data.Point{data.NewPointFloat(data.PointTypeErrorCount, "", float64(sd.config.ErrorCount))}
			err := SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
			if err != nil {
				log.Println("Error sending error points:", err)
			}
		case <-sd.fw.check.C:
			sd.fwCheck()
		case <-sd.fw.timeout.C:
			sd.fwTimeout()
		case e, ok := <-watcher.Events:
			if ok {
				if sd.fwFileEvent(e.Name) {
					sd.fwConfigChanged()
				}
				if e.Name == sd.config.Port {
					switch e.Op {
					case fsnotify.Remove:
						closePort()
					case fsnotify.Create:
						openPort()
					}
				}
			}
		case rd := <-serialReadData:
			sd.lastRx = time.Now()

			if sd.shell() {
				// Any line is evidence the far end is alive. The shell
				// protocol has no framing beyond the line itself, so
				// decoding is only classification.
				if !sd.config.Connected {
					sd.setConnected(true)
					sd.fwScheduleCheck()
				}

				// SMP frames share the console with everything else,
				// and may follow the shell prompt on the same line
				if i := smpFrameStart(rd); i >= 0 {
					sd.fwHandleFrame(rd[i:])
					break
				}

				shellPoints, shellAdmin := sd.handleShellLine(string(rd))
				shellPoints = dropSerialConfigPoints(shellPoints)
				for _, p := range shellPoints {
					sd.fwReport(p)
				}
				sd.config.Rx++
				sd.ratePointCount += len(shellPoints)

				if !sd.config.SyncParent && len(shellPoints) > 0 {
					err := data.MergePoints(sd.config.ID, shellPoints, &sd.config)
					if err != nil {
						log.Println("error merging new points:", err)
					}
				}

				sd.publishReadResults(shellPoints, shellAdmin)
				break
			}

			if sd.config.Debug >= 8 {
				log.Println("SER RX RAW:", test.HexDump(rd))
			}

			// decode serial packet
			seq, subject, payload, err := SerialDecode(rd)
			if err != nil {
				log.Printf("Serial framing error (sub:%v): %v", subject, err)

				var t string
				var cnt int

				if subject == "phr" {
					t = data.PointTypeErrorCountHR
					sd.config.ErrorCountHR++
					cnt = sd.config.ErrorCountHR
				} else {
					t = data.PointTypeErrorCount
					sd.config.ErrorCount++
					cnt = sd.config.ErrorCount
				}

				err := SendSamples(sd.nc, sd.config.ID, sd.config, []data.Point{data.NewPointFloat(t, "", float64(cnt))}, false)
				if err != nil {
					log.Println("Error sending error points:", err)
				}

				break
			}

			if subject == "ack" {
				if sd.config.Debug >= 4 {
					log.Printf("SER RX (%v) seq:%v sub:%v", sd.config.Description, seq, subject)
				}
				// TODO we need to handle acks, retries, etc
				if dlState.name != "" {
					if seq == dlState.seq {
						if dlState.currentBlock == -1 {
							log.Println("File download finished: ", dlState.name)
							dlFileStop()
						} else {
							dlState.currentBlock++
							dlFileSend()
						}
					}
				}
				break
			}

			if subject == "phr" {
				// we have high rate points
				sd.config.HrRx++
				if sd.natsSubHRUp != "" {
					err := sd.nc.Publish(sd.natsSubHRUp, payload)
					if err != nil {
						log.Println("Error publishing HR data:", err)
					}
				}
				sd.ratePointCountHR++
				// we're done
				break
			}

			if subject == "log" {
				points := data.Points{data.NewPointString(data.PointTypeLog, "", string(payload))}

				if sd.config.Debug >= 1 {
					log.Printf("Serial client %v: log: %v\n",
						sd.config.Description, string(payload))
				}
				err := sendPoints(sd.nc, sd.natsSubSerialPoints, points, false, samplePolicy)
				if err != nil {
					log.Println("Error sending log point from MCU:", err)
				}
			}

			// decode binary payload
			points, errDecode := data.DecodePoints(payload)
			points = dropSerialConfigPoints(points)
			var adminPoints data.Points

			sd.config.Rx++

			// make sure time is set on all points
			for i, p := range points {
				if p.Time.Year() <= 1980 {
					points[i].Time = time.Now()
				}
			}

			sd.ratePointCount += len(points)

			if errDecode == nil && len(points) > 0 {
				if sd.config.Debug >= 4 {
					log.Printf("SER RX (%v) seq:%v sub:%v\n%v", sd.config.Description, seq, subject, points)
				}

				// send response
				err := sd.sendPointsToDevice(seq, false, "ack", nil)
				if err != nil {
					log.Println("Error sending ack to device:", err)
				}

				if !sd.config.SyncParent {
					err = data.MergePoints(sd.config.ID, points, &sd.config)
					if err != nil {
						log.Println("error merging new points:", err)
					}
				}
			} else {
				log.Println("Error decoding serial packet from device:",
					sd.config.Description, errDecode)
				sd.config.ErrorCount++
				adminPoints = append(adminPoints,
					data.NewPointFloat(data.PointTypeErrorCount, "", float64(sd.config.ErrorCount)))
			}

			sd.publishReadResults(points, adminPoints)

		case pts := <-sd.newPoints:
			if pts.ID != sd.config.ID {
				// Points of every node below this one arrive here as
				// well. They configure those nodes, not the serial
				// link, and are not for the MCU.
				sd.mergeChildPoints(pts)
				break
			}

			op := false
			updateNatsSubjects := false
			fwPathChanged := false
			fwApply := false
			for _, p := range pts.Points {
				// check if any of the config changes should cause us to re-open the port
				if p.Type == data.PointTypePort ||
					p.Type == data.PointTypeBaud ||
					p.Type == data.PointTypeDisabled ||
					p.Type == data.PointTypeProtocol ||
					p.Type == data.PointTypeMaxMessageLength {
					op = true
				}

				if p.Type == data.PointTypePort {
					err := watcher.Add(filepath.Dir(p.Txt()))
					if err != nil {
						log.Println("Error adding watcher on serial port name change:", p.Txt())
					}
				}

				if p.Type == data.PointTypeDisabled {
					if p.Val() == 0 {
						closePort()
					} else {
						op = true
					}
				}

				if p.Type == data.PointTypeHRDest {
					updateNatsSubjects = true
				}

				if p.Type == data.PointTypeSyncParent {
					updateNatsSubjects = true
				}

				// guard against the port being closed: a debug point can
				// arrive at any time, including before the port opens
				if p.Type == data.PointTypeDebug && sd.port != nil {
					sd.port.SetDebug(int(p.Val()))
				}

				if p.Type == data.PointTypeFirmwarePath {
					if p.Txt() != "" {
						err := watcher.Add(filepath.Dir(p.Txt()))
						if err != nil {
							log.Println("Error adding watcher for:", p.Txt())
						}
					}
					fwPathChanged = true
				}

				// cleared to retry an image the MCU did not keep
				if p.Type == data.PointTypeFwAttemptHash {
					fwPathChanged = true
				}

				if p.Type == data.PointTypeFwApply && p.Val() != 0 && sd.shell() {
					fwApply = true
				}

				if p.Type == data.PointTypeDownload {
					if p.Txt() == "" {
						log.Println("Stopping download: ", dlState.name)
						dlFileStop()
					} else {
						dlFileStart(p.Txt())
						log.Println("Starting download: ", p.Txt())
					}
				}
			}

			err := data.MergePoints(pts.ID, pts.Points, &sd.config)
			if err != nil {
				log.Println("error merging new points:", err)
			}

			if updateNatsSubjects {
				sd.populateNatsSubjects()
			}

			if op {
				openPort()
			}

			if fwPathChanged {
				sd.fwConfigChanged()
			}

			if fwApply {
				sd.fwApply()
			}

			if sd.port == nil {
				break
			}

			if sd.config.ErrorCountReset {
				points := data.Points{
					data.NewPointFloat(data.PointTypeErrorCount, "", 0),
					data.NewPointFloat(data.PointTypeErrorCountReset, "", 0),
				}
				err = SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
				if err != nil {
					log.Println("Error resetting MCU error count:", err)
				}

				sd.config.ErrorCountReset = false
				sd.config.ErrorCount = 0
			}

			if sd.config.ErrorCountResetHR {
				points := data.Points{
					data.NewPointFloat(data.PointTypeErrorCountHR, "", 0),
					data.NewPointFloat(data.PointTypeErrorCountResetHR, "", 0),
				}
				err = SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
				if err != nil {
					log.Println("Error resetting MCU error count:", err)
				}

				sd.config.ErrorCountResetHR = false
				sd.config.ErrorCountHR = 0
			}

			if sd.config.RxReset {
				points := data.Points{
					data.NewPointFloat(data.PointTypeRx, "", 0),
					data.NewPointFloat(data.PointTypeRxReset, "", 0),
				}
				err = SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
				if err != nil {
					log.Println("Error resetting MCU error count:", err)
				}

				sd.config.RxReset = false
				sd.config.Rx = 0
			}

			if sd.config.HrRxReset {
				points := data.Points{
					data.NewPointFloat(data.PointTypeHrRx, "", 0),
					data.NewPointFloat(data.PointTypeHrRxReset, "", 0),
				}
				err = SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
				if err != nil {
					log.Println("Error resetting MCU error count:", err)
				}

				sd.config.HrRxReset = false
				sd.config.HrRx = 0
			}

			if sd.config.TxReset {
				points := data.Points{
					data.NewPointFloat(data.PointTypeTx, "", 0),
					data.NewPointFloat(data.PointTypeTxReset, "", 0),
				}
				err = SendSamples(sd.nc, sd.config.ID, sd.config, points, false)
				if err != nil {
					log.Println("Error resetting MCU error count:", err)
				}

				sd.config.TxReset = false
				sd.config.Tx = 0
			}

			// check if we have any points that need sent to MCU
			if !sd.config.SyncParent {
				toSend := data.Points{}
				for _, p := range pts.Points {
					switch p.Type {
					case data.PointTypePort,
						data.PointTypeBaud,
						data.PointTypeDescription,
						data.PointTypeErrorCount,
						data.PointTypeErrorCountReset,
						data.PointTypeRxReset,
						data.PointTypeTxReset,
						// SIOT-side link configuration; the MCU has no use
						// for these and should not be told about them
						data.PointTypeProtocol,
						data.PointTypeTimeout,
						data.PointTypeLogConsole,
						data.PointTypeFirmwarePath,
						data.PointTypeFwAttemptHash,
						data.PointTypeFieldMode:
						continue
					}

					// sent by fwApply with the type the MCU expects
					if p.Type == data.PointTypeFwApply && sd.shell() {
						continue
					}

					// strip off Origin as MCU does not need that
					p.Origin = ""
					toSend = append(toSend, p)
				}

				if len(toSend) > 0 {
					if sd.shell() {
						err := sd.sendPointsToDeviceShell(toSend)
						if err != nil {
							log.Println("Error sending points to serial device:", err)
						}
					} else {
						sd.wrSeq++
						err := sd.sendPointsToDevice(sd.wrSeq, false, "", toSend)
						if err != nil {
							log.Println("Error sending points to serial device:", err)
						}
					}
				}
			}

		case pts := <-sd.newEdgePoints:
			if pts.ID != sd.config.ID && !sd.holdsChild(pts.ID) {
				break
			}
			err := data.MergeEdgePoints(pts.ID, pts.Parent, pts.Points, &sd.config)
			if err != nil {
				log.Println("error merging new points:", err)
			}

		case sData := <-sd.sendPointsCh:
			if sd.shell() {
				err := sd.sendPointsToDeviceShell(sData.points)
				if err != nil {
					log.Println("Error sending data to device: ", err)
				}
				break
			}

			err := sd.sendPointsToDevice(sData.seq, sData.ack, sData.subject, sData.points)
			if err != nil {
				log.Println("Error sending data to device: ", err)
			}

			// TODO need to send edge points to MCU, not implemented yet
		}
	}

	log.Println("Stopping serial client:", sd.config.Description)
	closePort()
	if sd.parentSubscription != nil {
		err := sd.parentSubscription.Unsubscribe()
		if err != nil {
			log.Println("Error unsubscribing:", err)
		}
	}

	return nil

}

// holdsChild reports whether a node is one of the child nodes the client
// keeps in its configuration, which are its files.
func (sd *SerialDevClient) holdsChild(id string) bool {
	for _, f := range sd.config.Files {
		if f.ID == id {
			return true
		}
	}
	return false
}

// mergeChildPoints merges points of a node below this one into the
// configuration, if the client keeps that node.
func (sd *SerialDevClient) mergeChildPoints(pts NewPoints) {
	if !sd.holdsChild(pts.ID) {
		return
	}
	if err := data.MergePoints(pts.ID, pts.Points, &sd.config); err != nil {
		log.Println("error merging new points:", err)
	}
}

// Stop sends a signal to the Run function to exit
func (sd *SerialDevClient) Stop(_ error) {
	close(sd.stop)
}

// Points is called by the Manager when new points for this
// node are received.
func (sd *SerialDevClient) Points(nodeID string, points []data.Point) {
	sd.newPoints <- NewPoints{nodeID, "", points}
}

// EdgePoints is called by the Manager when new edge points for this
// node are received.
func (sd *SerialDevClient) EdgePoints(nodeID, parentID string, points []data.Point) {
	sd.newEdgePoints <- NewPoints{nodeID, parentID, points}
}
