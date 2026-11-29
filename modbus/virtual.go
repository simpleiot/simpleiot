package modbus

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// VirtualPortPrefix marks a serial port name as a virtual bus. A port named
// "virtual:<name>" attaches to the in-process bus called <name> instead of
// opening a serial device.
const VirtualPortPrefix = "virtual:"

// virtualQueueLen is how many frames a port holds before further frames are
// dropped, as a UART drops bytes it has no room for.
const virtualQueueLen = 16

// IsVirtualPort reports whether port names a virtual bus.
func IsVirtualPort(port string) bool {
	return strings.HasPrefix(port, VirtualPortPrefix)
}

// virtualBus connects one client to any number of servers. Every frame the
// client writes reaches every server, and every frame a server writes reaches
// the client, as on an RS-485 line where only the addressed device answers.
type virtualBus struct {
	client  *VirtualPort
	servers map[*VirtualPort]struct{}
}

var (
	virtualBusesLock sync.Mutex
	virtualBuses     = map[string]*virtualBus{}
)

// VirtualPort is one device's connection to a virtual bus. Each Read returns
// one whole frame written by the other side of the bus, so the port needs no
// respreader to find where a frame ends.
type VirtualPort struct {
	name    string
	role    TransportClientServer
	timeout time.Duration
	frames  chan []byte
	closed  chan struct{}
	once    sync.Once
	pending []byte
}

// OpenVirtualPort attaches to the virtual bus named by port, which carries the
// VirtualPortPrefix. A bus has at most one client, as an RTU line has one
// client polling its servers.
//
// A Read that waits longer than timeout returns io.EOF, as a respreader does,
// so a client gives up on a device that does not answer. A timeout of zero
// waits until a frame arrives, which suits a server.
func OpenVirtualPort(port string, role TransportClientServer, timeout time.Duration) (*VirtualPort, error) {
	name := strings.TrimPrefix(port, VirtualPortPrefix)
	if name == "" {
		return nil, fmt.Errorf("virtual bus name is empty: %q", port)
	}

	virtualBusesLock.Lock()
	defer virtualBusesLock.Unlock()

	bus := virtualBuses[name]
	if bus == nil {
		bus = &virtualBus{servers: map[*VirtualPort]struct{}{}}
		virtualBuses[name] = bus
	}

	p := &VirtualPort{
		name:    name,
		role:    role,
		timeout: timeout,
		frames:  make(chan []byte, virtualQueueLen),
		closed:  make(chan struct{}),
	}

	switch role {
	case TransportClient:
		if bus.client != nil {
			return nil, fmt.Errorf("virtual bus %v already has a client", name)
		}
		bus.client = p
	case TransportServer:
		bus.servers[p] = struct{}{}
	default:
		return nil, fmt.Errorf("invalid virtual port role: %v", role)
	}

	return p, nil
}

// Read returns the next frame. It returns io.EOF when the port is closed or
// the timeout passes with no frame.
func (p *VirtualPort) Read(b []byte) (int, error) {
	if len(p.pending) == 0 {
		var timeout <-chan time.Time
		if p.timeout > 0 {
			t := time.NewTimer(p.timeout)
			defer t.Stop()
			timeout = t.C
		}

		select {
		case f := <-p.frames:
			p.pending = f
		case <-p.closed:
			return 0, io.EOF
		case <-timeout:
			return 0, io.EOF
		}
	}

	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}

// Write delivers a copy of b to the other side of the bus. A frame with no
// device to receive it is discarded, as it would be on a wire. A client
// discards any frame still waiting to be read first, so a reply that arrived
// after its request timed out is not taken as the reply to this one.
func (p *VirtualPort) Write(b []byte) (int, error) {
	select {
	case <-p.closed:
		return 0, io.ErrClosedPipe
	default:
	}

	if p.role == TransportClient {
		p.pending = nil
	drain:
		for {
			select {
			case <-p.frames:
			default:
				break drain
			}
		}
	}

	virtualBusesLock.Lock()
	defer virtualBusesLock.Unlock()

	bus := virtualBuses[p.name]
	if bus == nil {
		return len(b), nil
	}

	if p.role == TransportClient {
		for s := range bus.servers {
			s.deliver(b)
		}
	} else if bus.client != nil {
		bus.client.deliver(b)
	}

	return len(b), nil
}

func (p *VirtualPort) deliver(b []byte) {
	f := make([]byte, len(b))
	copy(f, b)
	select {
	case p.frames <- f:
	default:
	}
}

// Close detaches the port from its bus and releases a pending Read.
func (p *VirtualPort) Close() error {
	p.once.Do(func() {
		close(p.closed)

		virtualBusesLock.Lock()
		defer virtualBusesLock.Unlock()

		bus := virtualBuses[p.name]
		if bus == nil {
			return
		}
		if bus.client == p {
			bus.client = nil
		}
		delete(bus.servers, p)
		if bus.client == nil && len(bus.servers) == 0 {
			delete(virtualBuses, p.name)
		}
	})
	return nil
}
