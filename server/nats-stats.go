package server

import (
	"fmt"
	"log"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/client"
	"github.com/simpleiot/simpleiot/data"
)

// natsStatsPoints reads the embedded server's statistics as points for a
// metrics node of type natsServer.
func natsStatsPoints(s *server.Server) (data.Points, error) {
	v, err := s.Varz(nil)
	if err != nil {
		return nil, fmt.Errorf("error reading NATS server statistics: %w", err)
	}
	j, err := s.Jsz(nil)
	if err != nil {
		return nil, fmt.Errorf("error reading JetStream statistics: %w", err)
	}

	now := time.Now()
	pt := func(typ, key string, value float64) data.Point {
		p := data.NewPointFloat(typ, key, value)
		p.Time = now
		return p
	}

	// JetStream counts messages before compression, so the store's files
	// are measured as well
	onDisk, err := dirBytes(j.Config.StoreDir)
	if err != nil {
		return nil, fmt.Errorf("error measuring the store directory: %w", err)
	}

	return data.Points{
		pt(data.PointTypeMetricNatsServerStoreBytes, "0", float64(j.Store)),
		pt(data.PointTypeMetricNatsServerStoreDisk, "0", float64(onDisk)),
		pt(data.PointTypeMetricNatsServerAPIErrors, "0", float64(j.API.Errors)),
		pt(data.PointTypeMetricNatsServerSlowConsumers, "0", float64(v.SlowConsumers)),
		pt(data.PointTypeMetricNatsServerConnections, "0", float64(v.Connections)),
		pt(data.PointTypeMetricNatsServerStaleConnections, "0", float64(v.StaleConnections)),
		pt(data.PointTypeMetricNatsServerMsgs, data.PointKeyIn, float64(v.InMsgs)),
		pt(data.PointTypeMetricNatsServerMsgs, data.PointKeyOut, float64(v.OutMsgs)),
		pt(data.PointTypeMetricNatsServerBytes, data.PointKeyIn, float64(v.InBytes)),
		pt(data.PointTypeMetricNatsServerBytes, data.PointKeyOut, float64(v.OutBytes)),
	}, nil
}

// serveNatsStats answers client.SubjectNatsStats on nc, the server's
// full-access connection. User and device credentials are not granted the
// subject.
func serveNatsStats(nc *nats.Conn, s *server.Server) (*nats.Subscription, error) {
	return nc.Subscribe(client.SubjectNatsStats, func(msg *nats.Msg) {
		reply := nats.NewMsg(msg.Reply)
		pts, err := natsStatsPoints(s)
		if err != nil {
			reply.Header.Set(client.NatsStatsErrorHeader, err.Error())
		} else {
			reply.Data = pts.Encode()
		}
		if err := msg.RespondMsg(reply); err != nil {
			log.Println("Error answering NATS statistics request:", err)
		}
	})
}
