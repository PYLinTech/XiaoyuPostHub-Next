//go:build !windows

package service

import (
	"math"
	"syscall"
)

func diskAvailableBytes(dir string) (int64, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	bsize := uint64(st.Bsize)
	avail := st.Bavail
	if bsize == 0 || avail == 0 {
		return 0, nil
	}
	if avail > uint64(math.MaxInt64)/bsize {
		return math.MaxInt64, nil
	}
	return int64(avail * bsize), nil
}
