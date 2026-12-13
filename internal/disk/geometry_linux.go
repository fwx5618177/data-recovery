package disk

import (
	"os"

	"golang.org/x/sys/unix"
)

// Linux block devices support SEEK_END. Use BLKSSZGET for the logical sector.
func deviceGeometry(f *os.File) (int, int64) {
	sector, err := unix.IoctlGetUint32(int(f.Fd()), unix.BLKSSZGET)
	if err != nil || sector < 512 || sector > 65536 {
		return 512, 0
	}
	return int(sector), 0
}
