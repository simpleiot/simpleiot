package client_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

func metricsNode(t *testing.T, nc *nats.Conn, id string) client.Metrics {
	t.Helper()
	nodes, err := client.GetNodesType[client.Metrics](nc, "all", id)
	if err != nil || len(nodes) == 0 {
		return client.Metrics{}
	}
	return nodes[0]
}

// A new system node samples every 5 s and marks every reading as a
// sample, and the other types keep their period.
func TestMetricsRecordDefaults(t *testing.T) {
	nc, root, stop := scopeTestServer(t)
	defer stop()

	// the UI adds a node before its type is chosen
	sendScopeNode(t, nc, client.Metrics{ID: "sys", Parent: root.ID, Description: "sys"})
	sendScopeNode(t, nc, client.Metrics{ID: "app", Parent: root.ID, Description: "app",
		Type: data.PointValueApp})
	waitFor(t, 5*time.Second, "app period", func() bool {
		return metricsNode(t, nc, "app").Period == 120
	})
	if p := metricsNode(t, nc, "sys").Period; p != 0 {
		t.Errorf("period %v set before the type is known", p)
	}

	unmarked := make(chan string, 100)
	samples := make(chan string, 1000)
	sub, err := nc.Subscribe("p.sys.*.*", func(msg *nats.Msg) {
		pts, err := data.DecodePoints(msg.Data)
		if err != nil || len(pts) == 0 {
			return
		}
		if msg.Header.Get(client.RecordPolicyHeader) == "sample" {
			samples <- pts[0].Type
		} else {
			unmarked <- pts[0].Type
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	typ := data.NewPointString(data.PointTypeType, "", data.PointValueSystem)
	typ.Origin = "test"
	if err := client.SendNodePoint(nc, "sys", typ, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "system defaults", func() bool {
		return metricsNode(t, nc, "sys").Period == 5
	})

	// readings arrive after one period
	waitFor(t, 10*time.Second, "a reading", func() bool {
		for {
			select {
			case typ := <-samples:
				if typ == data.PointTypeMetricSysLoad {
					return true
				}
			default:
				return false
			}
		}
	})
	time.Sleep(100 * time.Millisecond)

	config := map[string]bool{data.PointTypeType: true, data.PointTypePeriod: true}
	for len(unmarked) > 0 {
		if typ := <-unmarked; !config[typ] {
			t.Errorf("%v is not marked as a sample", typ)
		}
	}

	// throttling is stored at once, with the sample before each change
	for i, v := range []float64{0, 1, 1, 0} {
		sendSample(t, nc, "sys", data.PointTypeMetricSysCoolingState, v)
		time.Sleep(time.Duration(i+1) * time.Millisecond)
	}
	s := storedPoints(t, nc, root.ID, root.ID, "sys", data.PointTypeMetricSysCoolingState+".0")
	if fmt.Sprint(s) != "[0 1 1 0]" {
		t.Errorf("cooling states stored: %v", s)
	}
}
