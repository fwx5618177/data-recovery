package disk

import (
	"math"
	"os"

	"golang.org/x/sys/unix"
)

// macOS raw disks can return zero for both Stat.Size and SEEK_END.
// Darwin's sys/disk.h defines _IOR('d', 24, uint32_t) and _IOR('d', 25, uint64_t).
func deviceGeometry(f *os.File) (int, int64) {
	const (
		dkiocGetBlockSize  = 0x40046418
		dkiocGetBlockCount = 0x40086419
	)
	sector, err := unix.IoctlGetInt(int(f.Fd()), dkiocGetBlockSize)
	if err != nil || sector < 512 || sector > 65536 {
		return 512, 0
	}
	blocks, err := unix.IoctlGetInt(int(f.Fd()), dkiocGetBlockCount)
	if err != nil || blocks <= 0 || int64(blocks) > math.MaxInt64/int64(sector) {
		return sector, 0
	}
	return sector, int64(blocks) * int64(sector)
}
