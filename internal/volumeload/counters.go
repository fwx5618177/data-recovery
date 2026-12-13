package volumeload

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// Linux reports 512-byte sectors regardless of the logical block size.
// https://docs.kernel.org/block/stat.html
func linuxRates(first, last string, elapsed time.Duration) (Reading, error) {
	a, b := strings.Fields(first), strings.Fields(last)
	if len(a) < 11 || len(b) != len(a) {
		return Reading{}, errUnavailable
	}
	diff := func(i int) (float64, bool) {
		x, e := strconv.ParseUint(a[i], 10, 64)
		y, f := strconv.ParseUint(b[i], 10, 64)
		if e != nil || f != nil || y < x {
			return 0, false
		}
		return float64(y - x), true
	}
	read, r := diff(2)
	write, w := diff(6)
	ticks, ok := diff(9)
	if !r || !w || !ok || elapsed < time.Millisecond {
		return Reading{}, errUnavailable
	}
	busy := 100 * ticks / float64(elapsed.Milliseconds())
	return measured(read*512/elapsed.Seconds(), write*512/elapsed.Seconds(), &busy, elapsed)
}

func linuxBus(path string) string {
	switch {
	case strings.Contains(path, "/usb"):
		return "USB"
	case strings.Contains(path, "/nvme/"):
		return "NVMe"
	case strings.Contains(path, "/ata"):
		return "ATA"
	case strings.Contains(path, "/mmc_host/"):
		return "MMC"
	case strings.Contains(path, "/virtio"):
		return "VirtIO"
	}
	return ""
}

// Darwin iostat displays a since-boot average first. Accept only the second,
// one-second measurement for exactly the device requested, never a wildcard.
func darwinRate(out, device string) (Reading, error) {
	f := strings.Fields(out)
	if len(f) != 10 || f[0] != device || f[1] != "KB/t" || f[2] != "tps" || f[3] != "MB/s" {
		return Reading{}, errUnavailable
	}
	mb, err := strconv.ParseFloat(f[9], 64)
	bps := mb * (1 << 20)
	if err != nil || bps < 0 || math.IsNaN(bps) || math.IsInf(bps, 0) {
		return Reading{}, errUnavailable
	}
	return Reading{IntervalMs: 1000, TotalBps: &bps}, nil
}
