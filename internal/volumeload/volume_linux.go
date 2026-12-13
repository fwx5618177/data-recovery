package volumeload

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func resolvePlatform(_ context.Context, _ string, info os.FileInfo) (source, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return source{}, errUnavailable
	}
	// Use only the mounted block instance identified by st_dev. A partition
	// or device mapper volume is never silently replaced by an entire disk.
	path, err := filepath.EvalSymlinks(fmt.Sprintf("/sys/dev/block/%d:%d", unix.Major(st.Dev), unix.Minor(st.Dev)))
	if err != nil || !strings.HasPrefix(path, "/sys/devices/") {
		return source{}, errUnavailable
	}
	device := filepath.Base(path)
	stat := filepath.Join(path, "stat")
	return source{key: path, device: device, bus: linuxBus(path), scope: "volume", measure: func(ctx context.Context) (Reading, error) {
		first, err := os.ReadFile(stat)
		if err != nil {
			return Reading{}, errUnavailable
		}
		start := time.Now()
		if e := waitInterval(ctx); e != nil {
			return Reading{}, e
		}
		last, err := os.ReadFile(stat)
		if err != nil {
			return Reading{}, errUnavailable
		}
		return linuxRates(string(first), string(last), time.Since(start))
	}}, nil
}
