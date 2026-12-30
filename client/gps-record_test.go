package client_test

import (
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/server"
)

// gpsHistory returns the stored points of a type that the client published,
// leaving out those sent to create the node
func gpsHistory(t *testing.T, nc *nats.Conn, root, typ string) data.Points {
	t.Helper()
	var ret data.Points
	for _, p := range storedHistory(t, nc, root, root, "gps", typ) {
		if p.Origin == "" {
			ret = append(ret, p)
		}
	}
	return ret
}

// Fixes are stored whole whatever policy is on the node, and the last one is
// stored when the source stops.
func TestGPSRecord(t *testing.T) {
	nc, root, stop := scopeTestServer(t)
	defer stop()

	var mu sync.Mutex
	live := map[string][]float64{}
	sub, err := nc.Subscribe("up.gps.gps.*.*", func(msg *nats.Msg) {
		pts, err := data.DecodePoints(msg.Data)
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, p := range pts {
			live[p.Type] = append(live[p.Type], p.Val())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	count := func(typ string) int {
		mu.Lock()
		defer mu.Unlock()
		return len(live[typ])
	}

	sendScopeNode(t, nc, client.GPS{ID: "gps", Parent: root.ID, Description: "gps", Disabled: true,
		Source: data.PointValueGPSSourceSim, SimLatitude: 40, SimLongitude: -75,
		SimSpeed: 100, SimHeading: 45, SimHeadingRate: 0.001, Period: 0.1})
	setPolicy(t, nc, "gps", "latitude", "change")
	setPolicy(t, nc, "gps", "", "none")

	disable := func(v float64) {
		p := data.NewPointFloat(data.PointTypeDisabled, "", v)
		p.Origin = "test"
		if err := client.SendNodePoint(nc, "gps", p, true); err != nil {
			t.Fatal(err)
		}
	}
	disable(0)
	waitFor(t, 15*time.Second, "30 fixes", func() bool { return count("latitude") >= 30 })
	disable(1)
	time.Sleep(500 * time.Millisecond)

	history := func(typ string) data.Points {
		return gpsHistory(t, nc, root.ID, typ)
	}
	lat, lon := history("latitude"), history("longitude")
	// 100 m/s stores a fix each half second, of ten a second
	if n := count("latitude"); len(lat) < 5 || len(lat) > n/3 {
		t.Errorf("stored %v of %v fixes", len(lat), n)
	}
	if len(lat) != len(lon) {
		t.Fatalf("stored %v latitudes and %v longitudes", len(lat), len(lon))
	}
	for i := range lat {
		if !lat[i].Time.Equal(lon[i].Time) {
			t.Errorf("fix %v is split: %v and %v", i, lat[i].Time, lon[i].Time)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	last := live["latitude"][len(live["latitude"])-1]
	if got := lat[len(lat)-1].Val(); got != last {
		t.Errorf("last stored latitude %v, want the last fix %v", got, last)
	}
	rx := history("rx")
	if len(rx) > len(lat)+1 {
		t.Errorf("stored %v counts for %v fixes", len(rx), len(lat))
	}
	if got := rx[len(rx)-1].Val(); got != live["rx"][len(live["rx"])-1] {
		t.Errorf("last stored count %v", got)
	}
}

// The last fix is stored when the instance stops
func TestGPSRecordShutdown(t *testing.T) {
	opts := server.TestServerOptions
	nc, root, stop, err := server.TestServerOpts(opts)
	if err != nil {
		t.Fatal(err)
	}
	sendScopeNode(t, nc, client.GPS{ID: "gps", Parent: root.ID, Description: "gps",
		Source: data.PointValueGPSSourceSim, SimLatitude: 40, SimLongitude: -75,
		SimSpeed: 0.1, SimHeadingRate: 0.001, Period: 0.1})
	waitFor(t, 10*time.Second, "fixes", func() bool { return nodeValue(t, nc, "gps", "rx") > 5 })
	stopping := time.Now()
	stop()
	stopped := time.Now()

	nc, root, stop, err = server.TestServerOptsKeepStore(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	var before data.Points
	for _, p := range gpsHistory(t, nc, root.ID, "latitude") {
		if p.Time.Before(stopped) {
			before = append(before, p)
		}
	}
	if len(before) != 2 || before[1].Time.Before(stopping.Add(-300*time.Millisecond)) {
		t.Errorf("stored %v before the stop at %v, want the first fix and the last", before, stopping)
	}
}
