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

// A new system node samples every 5 s and limits what is stored, and the
// other types keep their period and set no policy.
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
		m := metricsNode(t, nc, "sys")
		return m.Period == 5 && m.RecordPolicy["0"] == "slope" &&
			m.RecordPolicy[data.PointTypeMetricSysCoolingState] == "change" &&
			m.RecordPeriod["0"] == 240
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

	config := map[string]bool{data.PointTypeType: true, data.PointTypePeriod: true,
		data.PointTypeRecordPolicy: true, data.PointTypeRecordPeriod: true}
	for len(unmarked) > 0 {
		if typ := <-unmarked; !config[typ] {
			t.Errorf("%v is not marked as a sample", typ)
		}
	}
	if m := metricsNode(t, nc, "app"); len(m.RecordPolicy) != 0 {
		t.Errorf("an app node set a policy: %v", m.RecordPolicy)
	}

	// throttling is stored at once
	for i, v := range []float64{0, 1, 1, 0} {
		sendSample(t, nc, "sys", data.PointTypeMetricSysCoolingState, v)
		time.Sleep(time.Duration(i+1) * time.Millisecond)
	}
	s := storedPoints(t, nc, root.ID, root.ID, "sys", data.PointTypeMetricSysCoolingState+".0")
	if fmt.Sprint(s) != "[0 1 0]" {
		t.Errorf("cooling states stored: %v", s)
	}
}

// A policy from a user is kept when the client starts again.
func TestMetricsRecordUserPolicy(t *testing.T) {
	nc, root, stop := scopeTestServer(t)
	defer stop()

	sendScopeNode(t, nc, client.Metrics{ID: "sys", Parent: root.ID, Description: "sys",
		Type: data.PointValueSystem, Period: 1,
		RecordPolicy: map[string]string{"0": "all"}})
	loaded := func() bool {
		return nodeValue(t, nc, "sys", data.PointTypeHostBootTime) != 0
	}
	waitFor(t, 5*time.Second, "client to start", loaded)
	if m := metricsNode(t, nc, "sys"); len(m.RecordPolicy) != 1 || m.RecordPolicy["0"] != "all" {
		t.Errorf("policy changed at the start: %v", m.RecordPolicy)
	}

	setPolicy(t, nc, "sys", "", "period")
	for _, v := range []float64{1, 0} {
		p := data.NewPointFloat(data.PointTypeDisabled, "", v)
		p.Origin = "test"
		if err := client.SendNodePoint(nc, "sys", p, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	typ := data.NewPointString(data.PointTypeType, "", data.PointValueSystem)
	typ.Origin = "test"
	if err := client.SendNodePoint(nc, "sys", typ, true); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if m := metricsNode(t, nc, "sys"); m.RecordPolicy["0"] != "period" {
		t.Errorf("policy after a restart: %v", m.RecordPolicy)
	}
}
