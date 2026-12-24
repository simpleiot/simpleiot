package server

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/simpleiot/simpleiot/store"
)

// storeUsage reports the bytes the embedded JetStream store holds: as NATS
// counts them, before compression, and as files on disk.
func storeUsage(s *server.Server) store.UsageFunc {
	return func() (uint64, uint64, error) {
		j, err := s.Jsz(nil)
		if err != nil {
			return 0, 0, fmt.Errorf("error reading JetStream statistics: %w", err)
		}
		onDisk, err := dirBytes(j.Config.StoreDir)
		if err != nil {
			return 0, 0, fmt.Errorf("error reading the store directory: %w", err)
		}
		return j.Store, onDisk, nil
	}
}

// dirBytes is the size of every file under dir. A file removed while the
// directory is read, as the store does with a block it has emptied, is left
// out.
func dirBytes(dir string) (uint64, error) {
	var n uint64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		n += uint64(info.Size())
		return nil
	})
	return n, err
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
