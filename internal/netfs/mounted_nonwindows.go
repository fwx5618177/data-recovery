//go:build !windows

package netfs

import "os"

func ordinaryEntry(os.FileInfo) bool { return true }
