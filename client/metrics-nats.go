package client

import (
	"errors"
	"log"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/simpleiot/simpleiot/data"
)

// SubjectNatsStats is answered by a server running the embedded NATS server
// with its statistics, encoded as points. Only full-access connections may
// request it.
const SubjectNatsStats = "server.natsStats"

// NatsStatsErrorHeader carries the error when the server could not read its
// statistics.
const NatsStatsErrorHeader = "error"

// natsPeriodic records the embedded NATS server's statistics on the node.
func (m *MetricsClient) natsPeriodic() {
	msg, err := m.nc.Request(SubjectNatsStats, nil, 5*time.Second)
	if errors.Is(err, nats.ErrNoResponders) {
		m.setError("no embedded NATS server on this instance")
		return
	}
	if err != nil {
		m.setError("error requesting NATS server statistics: " + err.Error())
		return
	}
	if e := msg.Header.Get(NatsStatsErrorHeader); e != "" {
		m.setError(e)
		return
	}

	pts, err := data.DecodePoints(msg.Data)
	if err != nil {
		m.setError("error decoding NATS server statistics: " + err.Error())
		return
	}

	if err := SendSamples(m.nc, m.config.ID, m.config, pts, false); err != nil {
		log.Println("Metrics: error sending points:", err)
	}

	m.setError("")
}
