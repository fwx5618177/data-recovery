// Package volumeload takes short, read-only OS counter samples for the
// storage behind selected directories. Readings apply to the whole counter
// instance, not just one directory. Never sum entries sharing an instance.
package volumeload

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type Reading struct {
	Directory   string   `json:"directory"`
	Available   bool     `json:"available"`
	Reason      string   `json:"reason,omitempty"`
	Device      string   `json:"device,omitempty"`
	Interface   string   `json:"interface,omitempty"`
	Scope       string   `json:"scope,omitempty"`
	IntervalMs  int64    `json:"intervalMs,omitempty"`
	ReadBps     *float64 `json:"readBps,omitempty"`
	WriteBps    *float64 `json:"writeBps,omitempty"`
	TotalBps    *float64 `json:"totalBps,omitempty"`
	BusyPercent *float64 `json:"busyPercent,omitempty"`
}

type source struct {
	key, device, bus, scope string
	measure                 func(context.Context) (Reading, error)
}

const interval = time.Second

var errUnavailable = errors.New("所选目录对应的本地存储计数器不可用")

// Sample returns one entry per selected directory, in input order. Duplicate
// devices share a sample. Each missing metric is nil, not an invented zero.
func Sample(ctx context.Context, dirs []string) []Reading {
	child, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return sample(child, dirs, resolve)
}

func resolve(ctx context.Context, dir string) (source, error) {
	if !filepath.IsAbs(dir) || strings.HasPrefix(dir, "//") || strings.HasPrefix(dir, `\\`) {
		return source{}, errUnavailable
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return source{}, errors.New("所选目录不可用或是链接")
	}
	return resolvePlatform(ctx, dir, info)
}

type resolveFunc func(context.Context, string) (source, error)

func sample(ctx context.Context, dirs []string, find resolveFunc) []Reading {
	dirs = slices.Clone(dirs)
	out := make([]Reading, len(dirs))
	queue := make(chan int, len(dirs))
	for i, dir := range dirs {
		out[i] = Reading{Directory: dir, Reason: "采样被取消或超时"}
		queue <- i
	}
	close(queue)
	type result struct {
		i       int
		reading Reading
	}
	done := make(chan result, len(dirs))
	var shared sync.Map
	// Bound both the fan-out and the caller's wait. Some OS metadata calls on
	// disconnected or sleeping volumes cannot be synchronously cancelled.
	for range min(len(dirs), 16) {
		go func() {
			for i := range queue {
				if ctx.Err() != nil {
					return
				}
				dir := dirs[i]
				s, err := find(ctx, dir)
				var r Reading
				if err == nil && ctx.Err() == nil {
					v, _ := shared.LoadOrStore(s.key, sync.OnceValues(func() (Reading, error) { return s.measure(ctx) }))
					r, err = v.(func() (Reading, error))()
				}
				if ctx.Err() != nil {
					return
				}
				if err != nil {
					r = Reading{Reason: err.Error()}
				} else {
					r.Available = true
				}
				r.Directory, r.Device, r.Interface, r.Scope = dir, s.device, s.bus, s.scope
				done <- result{i, r}
			}
		}()
	}
	for range dirs {
		select {
		case <-ctx.Done():
			return out
		case v := <-done:
			out[v.i] = v.reading
		}
	}
	return out
}

func waitInterval(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(interval):
		return nil
	}
}

func measured(read, write float64, busy *float64, elapsed time.Duration) (Reading, error) {
	total := read + write
	if elapsed.Milliseconds() < 1 || read < 0 || write < 0 || math.IsInf(total, 0) || math.IsNaN(total) {
		return Reading{}, errUnavailable
	}
	if busy != nil && (*busy < 0 || *busy > 100 || math.IsNaN(*busy)) {
		busy = nil
	}
	return Reading{IntervalMs: elapsed.Milliseconds(), ReadBps: &read, WriteBps: &write, TotalBps: &total, BusyPercent: busy}, nil
}
