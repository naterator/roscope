//go:build !unix

package roscope

import "os"

func fileID(_ os.FileInfo) (uint64, uint64) {
	return 0, 0
}
