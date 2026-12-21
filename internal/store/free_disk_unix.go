//go:build !windows

package store

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// freeDiskSpace returns the number of free bytes on the volume that contains
// path. It is used by the `migrate --check` report for SQLite (a migration can
// grow the database, so an operator should know how much headroom remains).
func freeDiskSpace(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, fmt.Errorf("Statfs(%q): %w", path, err)
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
