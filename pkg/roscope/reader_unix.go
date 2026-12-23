//go:build unix

package roscope

import (
	"os"
	"syscall"
)

func fileID(info os.FileInfo) (uint64, uint64) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
		return uint64(st.Dev), uint64(st.Ino)
	}
	return 0, 0
}
