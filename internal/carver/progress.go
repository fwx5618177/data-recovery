package carver

import (
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"data-recovery/internal/disk"
	"data-recovery/internal/types"
)

// ErrNoReadableData means the entire scan range was unreadable, including
// any bytes substituted with zeros by the resilient reader.
var ErrNoReadableData = errors.New("扫描范围内没有可读数据，请检查设备连接或使用镜像重试")

type readStats struct {
	skipped atomic.Int64
	filled  atomic.Int64
	mu      sync.Mutex
	gaps    []types.ScanGap
}

func (s *readStats) add(off, size int64, msg string, filled bool) {
	if size <= 0 {
		return
	}
	if filled {
		s.filled.Add(size)
	} else {
		s.skipped.Add(size)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := len(s.gaps); n > 0 {
		prev := &s.gaps[n-1]
		if prev.Offset+prev.Size == off && prev.Err == msg {
			prev.Size += size
			return
		}
	}
	if len(s.gaps) < 128 {
		s.gaps = append(s.gaps, types.ScanGap{Offset: off, Size: size, Err: msg})
	}
}

// ReadFailures returns totals across the main sweep and a bounded sample of
// absolute unreadable ranges. Detector probes and chunk overlap are excluded.
func (e *Engine) ReadFailures() (skipped, filled int64, gaps []types.ScanGap) {
	s := &e.failures
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.skipped.Load(), s.filled.Load(), append([]types.ScanGap(nil), s.gaps...)
}

type gapReader interface {
	ReadAtWithGaps([]byte, int64, func(disk.BadSector)) (int, error)
}

// readChunk accounts for the primary span exactly once. Overlap is read
// only to recognize signatures straddling the next boundary.
func (e *Engine) readChunk(buf []byte, offset, span int64) (int, error) {
	var n int
	var err error
	var zeros int64
	if r, ok := e.reader.(gapReader); ok {
		n, err = r.ReadAtWithGaps(buf, offset, func(g disk.BadSector) {
			size := min(g.Size, offset+span-g.Offset)
			if size > 0 {
				zeros += size
				e.failures.add(g.Offset, size, g.Err, true)
			}
		})
	} else {
		n, err = e.reader.ReadAt(buf, offset)
	}
	read := min(int64(n), span)
	if read < span {
		if err == nil {
			err = io.ErrUnexpectedEOF
		}
		e.failures.add(offset+read, span-read, err.Error(), false)
	}
	e.bytesScanned.Add(read - zeros)
	return n, err
}

// CommittedBytes advances only after every earlier chunk has been read
// without gaps, classified, and all its onFound callbacks have returned.
func (e *Engine) CommittedBytes() int64 { return e.committed.Load() }

func (s *readStats) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skipped.Store(0)
	s.filled.Store(0)
	s.gaps = nil
}
