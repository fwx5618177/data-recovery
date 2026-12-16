package recovery

import (
	"context"
	"sync"

	"data-recovery/internal/disk"
	"data-recovery/internal/fat"
)

// Allocate one 4 KiB bitmap page per touched group of 32768 clusters.
type fatOccupancy map[uint32]*[512]uint64

func (m fatOccupancy) mark(c uint32) {
	page := m[c>>15]
	if page == nil {
		page = new([512]uint64)
		m[c>>15] = page
	}
	page[(c>>6)&511] |= 1 << (c & 63)
}

func (m fatOccupancy) has(c uint32) bool {
	page := m[c>>15]
	return page != nil && page[(c>>6)&511]&(1<<(c&63)) != 0
}

// The directory walk publishes starts and dirs under Engine.mu. Expand
// live chains only on the first deleted preview/export for this partition.
type fatLiveIndex struct {
	starts []uint32
	dirs   fatOccupancy
	ready  bool
	mu     sync.Mutex
	files  fatOccupancy
}

func (l *fatLiveIndex) occupied(ctx context.Context, r disk.DiskReader, bs *fat.BootSector, base int64) (fatOccupancy, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.files != nil {
		return l.files, nil
	}
	files := make(fatOccupancy)
	table := &fatTableReader{DiskReader: r, start: base + int64(bs.FirstFATSector)*int64(bs.BytesPerSector), length: int64(bs.FATSize) * int64(bs.BytesPerSector)}
	for _, first := range l.starts {
		// Shared tails and cycles need only one visit. Even a broken link's
		// target is reserved when the target's own FAT entry was cleared.
		for c := first; c >= 2 && uint64(c) < uint64(bs.ClusterCount)+2 && c < fat.FatEntryBad && !files.has(c); {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			files.mark(c)
			next, err := fat.ReadFATEntry(table, bs, base, c)
			if err != nil {
				return nil, err
			}
			c = next
		}
	}
	l.files = files
	return files, nil
}

// Batch adjacent 2/4 byte FAT lookups without reading file payloads. A
// damaged neighbor must not make an otherwise readable FAT entry fail.
type fatTableReader struct {
	disk.DiskReader
	start, length int64
	page          [32768]byte
	pos           int64
	n             int
}

func (r *fatTableReader) ReadAt(p []byte, off int64) (int, error) {
	if off >= r.start && off-r.start <= r.length-int64(len(p)) {
		if off < r.pos || off-r.pos > int64(r.n-len(p)) {
			r.pos = r.start + (off-r.start)/int64(len(r.page))*int64(len(r.page))
			size := min(int64(len(r.page)), r.length-(r.pos-r.start))
			n, err := r.DiskReader.ReadAt(r.page[:size], r.pos)
			r.n = 0
			if err == nil && int64(n) == size {
				r.n = n
			}
		}
		if off-r.pos <= int64(r.n-len(p)) {
			return copy(p, r.page[off-r.pos:r.n]), nil
		}
	}
	return r.DiskReader.ReadAt(p, off)
}
