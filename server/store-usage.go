package server

import (
	"fmt"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/simpleiot/simpleiot/store"
)

// storeUsage reports the bytes the embedded JetStream store holds and the
// limit NATS set for it at start-up.
func storeUsage(s *server.Server) store.UsageFunc {
	return func() (uint64, uint64, error) {
		j, err := s.Jsz(nil)
		if err != nil {
			return 0, 0, fmt.Errorf("error reading JetStream statistics: %w", err)
		}
		if j.Config.MaxStore <= 0 {
			return j.Store, 0, nil
		}
		return j.Store, uint64(j.Config.MaxStore), nil
	}
}

// diskUsage reports the free and total space of the disk holding dir.
func diskUsage(dir string) store.DiskFunc {
	if dir == "" {
		dir = "."
	}
	return func() (uint64, uint64, error) {
		u, err := disk.Usage(dir)
		if err != nil {
			return 0, 0, err
		}
		return u.Free, u.Total, nil
	}
}
