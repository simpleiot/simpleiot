package client_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/server"
)

// TestShellyIOResyncsOnNewIP starts a client for a device that has no address
// yet, as one does when discovery creates its node before it learns where the
// device is, and then gives it one. The client asks the device what it is at
// the new address.
func TestShellyIOResyncsOnNewIP(t *testing.T) {
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/shelly":
			_, _ = w.Write([]byte(`{"type":"SHSW-1","mac":"AABBCCDDEEFF"}`))
		case "/settings":
			_, _ = w.Write([]byte(`{"name":"test device"}`))
		case "/status":
			_, _ = w.Write([]byte(`{"relays":[{"ison":true}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer dev.Close()

	nc, root, stop, err := server.TestServer()
	if err != nil {
		t.Fatal("Error starting test server: ", err)
	}
	defer stop()

	// the node sits under the root, where no client manager starts a client
	// for it, so the client below is the only one
	io := client.ShellyIo{
		ID:          data.NewID(),
		Parent:      root.ID,
		Description: "test device",
	}
	if err := client.SendNodeType(nc, io, "test"); err != nil {
		t.Fatal("Error sending node: ", err)
	}

	c := client.NewShellyIOClient(nc, io)
	done := make(chan error)
	go func() { done <- c.Run() }()
	defer func() {
		c.Stop(nil)
		if err := <-done; err != nil {
			t.Error("Run returned: ", err)
		}
	}()

	ip := strings.TrimPrefix(dev.URL, "http://")
	c.Points(io.ID, []data.Point{data.NewPointString(data.PointTypeIP, "", ip)})

	start := time.Now()
	for {
		nodes, err := client.GetNodes(nc, root.ID, io.ID, "", false)
		if err != nil {
			t.Fatal("Error getting node: ", err)
		}
		if len(nodes) > 0 {
			pts := nodes[0].Points
			typ, _ := pts.Find(data.PointTypeType, "")
			gen, _ := pts.Find(data.PointTypeGeneration, "")
			sw, _ := pts.Find(data.PointTypeSwitch, "0")
			if typ.Txt() == "SHSW-1" && gen.Val() == 1 && sw.Val() == 1 {
				return
			}
		}
		if time.Since(start) > 5*time.Second {
			t.Fatalf("device was not read at its new address: %v", nodes)
		}
		<-time.After(50 * time.Millisecond)
	}
}

// TestShellyIODrivesDeviceThatMissedStart starts a client for a controlled Gen1
// device that does not answer at first, as happens when Simple IoT starts
// before the network is up. Once the device answers, the client sends it the
// command it is waiting on.
func TestShellyIODrivesDeviceThatMissedStart(t *testing.T) {
	// The device does not answer for its first second, long enough for every
	// client started for it to miss its first contact.
	ready := time.Now().Add(time.Second)
	turnedOn := make(chan struct{}, 1)

	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/settings":
			_, _ = w.Write([]byte(`{"name":"test device"}`))
		case "/status":
			if time.Now().Before(ready) {
				http.Error(w, "not ready", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"relays":[{"ison":false}]}`))
		case "/relay/0":
			if r.URL.Query().Get("turn") == "on" {
				select {
				case turnedOn <- struct{}{}:
				default:
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer dev.Close()

	nc, root, stop, err := server.TestServer()
	if err != nil {
		t.Fatal("Error starting test server: ", err)
	}
	defer stop()

	io := client.ShellyIo{
		ID:          data.NewID(),
		Parent:      root.ID,
		Description: "test device",
		Type:        "SHSW-1",
		Generation:  1,
		IP:          strings.TrimPrefix(dev.URL, "http://"),
		Controlled:  true,
		SwitchSet:   map[string]bool{"0": true},
	}
	if err := client.SendNodeType(nc, io, "test"); err != nil {
		t.Fatal("Error sending node: ", err)
	}

	c := client.NewShellyIOClient(nc, io)
	done := make(chan error)
	go func() { done <- c.Run() }()
	defer func() {
		c.Stop(nil)
		if err := <-done; err != nil {
			t.Error("Run returned: ", err)
		}
	}()

	select {
	case <-turnedOn:
	case <-time.After(10 * time.Second):
		t.Fatal("device was never turned on after it started answering")
	}
}
