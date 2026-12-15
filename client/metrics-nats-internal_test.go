package client

import (
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
)

// TestNatsMetricsNoServer checks that a natsServer metrics node on an
// instance without an embedded server reports an error rather than
// staying silent.
func TestNatsMetricsNoServer(t *testing.T) {
	ns, err := server.NewServer(&server.Options{Port: -1, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	ns.Start()
	defer ns.Shutdown()
	if !ns.ReadyForConnections(5 * time.Second) {
		t.Fatal("NATS server failed to start")
	}

	nc, err := nats.Connect(ns.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()

	const id = "metrics-nats"
	sub, err := nc.SubscribeSync(SubjectNodePoints(id) + ".>")
	if err != nil {
		t.Fatal(err)
	}

	m := NewMetricsClient(nc, Metrics{ID: id, Type: data.PointValueNatsServer}).(*MetricsClient)
	m.natsPeriodic()

	msg, err := sub.NextMsg(5 * time.Second)
	if err != nil {
		t.Fatal("no point published:", err)
	}
	pts, err := data.DecodePoints(msg.Data)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 1 || pts[0].Type != data.PointTypeError || pts[0].Txt() == "" {
		t.Fatalf("expected an error point, got %v", pts)
	}
}
