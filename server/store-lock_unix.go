//go:build !windows

package server

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// lockStore takes the lock on the store in dir, which one process holds at
// a time: the server, or siot store trim. The returned function releases
// it; the operating system does so when the process ends.
func lockStore(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "siot.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("the store in %v is in use by another siot", dir)
		}
		return nil, fmt.Errorf("error locking the store in %v: %w", dir, err)
	}
	return func() { _ = f.Close() }, nil
}
