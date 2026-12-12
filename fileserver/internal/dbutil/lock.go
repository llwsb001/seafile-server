package dbutil

import (
	"fmt"
	"os"
	"syscall"
)

// LockDataDir keeps local Go writers and offline maintenance mutually exclusive.
// Lock the directory itself so pre-existing installations need no lock file.
// Closing the returned file releases the lock, including on process exit.
func LockDataDir(path string, maintenance bool) (*os.File, error) {
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if maintenance {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(dir.Fd()), mode|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, fmt.Errorf("cannot lock %s for MySQL access, stop conflicting services or maintenance: %w", path, err)
	}
	return dir, nil
}
