package client_test

import (
	"testing"

	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
	"github.com/simpleiot/simpleiot/server"
)

// TestNatsServerMetrics checks that a metrics node of type natsServer gets
// the embedded server's statistics.
func TestNatsServerMetrics(t *testing.T) {
	nc, root, stop, err := server.TestServer()
	if err != nil {
		t.Fatal("Error starting test server: ", err)
	}
	defer stop()

	m := client.Metrics{
		ID:          "metrics-nats",
		Parent:      root.ID,
		Description: "nats server",
		Type:        data.PointValueNatsServer,
		Period:      1,
	}
	if err := client.SendNodeType(nc, m, "test"); err != nil {
		t.Fatal("Error creating metrics node: ", err)
	}

	waitFor(t, promTestTimeout, "store use and its limit", func() bool {
		b, ok := nodePoint(t, nc, root.ID, m.ID, data.PointTypeMetricNatsServerStoreBytes, "")
		if !ok || b.Val() <= 0 {
			return false
		}
		limit, ok := nodePoint(t, nc, root.ID, m.ID, data.PointTypeMetricNatsServerStoreMax, "")
		return ok && limit.Val() >= b.Val()
	})

	waitFor(t, promTestTimeout, "connections and traffic", func() bool {
		c, ok := nodePoint(t, nc, root.ID, m.ID, data.PointTypeMetricNatsServerConnections, "")
		if !ok || c.Val() < 1 {
			return false
		}
		in, ok := nodePoint(t, nc, root.ID, m.ID, data.PointTypeMetricNatsServerMsgs, data.PointKeyIn)
		return ok && in.Val() > 0
	})

	if p, ok := nodePoint(t, nc, root.ID, m.ID, data.PointTypeError, ""); ok && p.Txt() != "" {
		t.Error("unexpected error point:", p.Txt())
	}
}
