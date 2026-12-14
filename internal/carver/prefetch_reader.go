package carver

import (
	"context"
	"io"

	"data-recovery/internal/disk"
)

// The collector borrows the entire current chunk until every detector is
// done with it. No header allocation or second device read on cache hits.
type bufferBackedReader struct {
	inner     disk.DiskReader
	bufferOff int64 // 缓冲区起始的磁盘偏移
	buffer    []byte
}

func newBufferBackedReader(inner disk.DiskReader, bufferOff int64, buffer []byte) *bufferBackedReader {
	return &bufferBackedReader{inner: inner, bufferOff: bufferOff, buffer: buffer}
}

func (b *bufferBackedReader) ReadAt(p []byte, off int64) (int, error) {
	if b.buffer != nil {
		need := int64(len(p))
		bufEnd := b.bufferOff + int64(len(b.buffer))
		// 完整落在 buffer 内 → 内存切片，零 IO
		if off >= b.bufferOff && off <= bufEnd-need {
			start := off - b.bufferOff
			return copy(p, b.buffer[start:start+need]), nil
		}
	}
	return b.inner.ReadAt(p, off)
}

func (b *bufferBackedReader) Open() error          { return b.inner.Open() }
func (b *bufferBackedReader) Close() error         { return b.inner.Close() }
func (b *bufferBackedReader) Size() (int64, error) { return b.inner.Size() }
func (b *bufferBackedReader) SectorSize() int      { return b.inner.SectorSize() }
func (b *bufferBackedReader) DevicePath() string   { return b.inner.DevicePath() }

// 编译期断言
var _ disk.DiskReader = (*bufferBackedReader)(nil)

// probeReader coalesces a run of short, forward probes outside the current
// chunk (audio frames, GIF blocks, JPEG entropy). One isolated false hit
// still costs only the requested read. Never speculate past the scan range.
type probeReader struct {
	disk.DiskReader
	ctx         context.Context
	limit       int64
	previousEnd int64
	start       int64
	window      []byte
}

func (r *probeReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if off < 0 || off >= r.limit {
		return 0, io.EOF
	}
	need := int64(len(p))
	if need > r.limit-off {
		n, err := r.ReadAt(p[:r.limit-off], off)
		if err == nil {
			err = io.EOF
		}
		return n, err
	}
	if rel := off - r.start; rel >= 0 && rel <= int64(len(r.window))-need {
		return copy(p, r.window[rel:]), nil
	}
	const maxProbe = 8192
	prev := r.previousEnd
	r.previousEnd = off + need
	if prev == 0 || off < prev-1 || off-prev > maxProbe || need > maxProbe || r.limit-off == need {
		return r.DiskReader.ReadAt(p, off)
	}
	const readAhead = 64 << 10
	if r.window == nil {
		r.window = make([]byte, 0, readAhead)
	}
	buf := r.window[:min(int64(readAhead), r.limit-off)]
	n, err := r.DiskReader.ReadAt(buf, off)
	r.window = nil
	if disk.IsReaderUnavailable(err) {
		return 0, err
	}
	if n < len(p) {
		// A bad sector in the speculative range must not hide a smaller valid read.
		return r.DiskReader.ReadAt(p, off)
	}
	r.start = off
	r.window = buf[:n]
	return copy(p, r.window), nil
}
