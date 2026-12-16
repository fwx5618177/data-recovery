package exfat

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
)

// AllocationBitmap stores the checked FAT mapping, not the allocation state.
// Re-read the relevant bits from the recovery reader before opening a deleted file.
type AllocationBitmap struct {
	clusters []uint32
	length   int64
	invalid  bool
}

func (s *Scanner) allocationMap(ctx context.Context, bs *BootSector, base int64, root []byte) *AllocationBitmap {
	for len(root) >= 32 && root[0] != 0 {
		entry := root[:32]
		root = root[32:]
		if entry[0] != 0x81 || entry[1]&1 != bs.ActiveFat {
			continue
		}
		b := &AllocationBitmap{length: (int64(bs.ClusterCount) + 7) / 8, invalid: true}
		if b.length < 1 || binary.LittleEndian.Uint64(entry[24:]) < uint64(b.length) {
			return b
		}
		c := binary.LittleEndian.Uint32(entry[20:])
		seen := make(map[uint32]bool)
		for remaining := b.length; remaining > 0; remaining -= bs.ClusterSize {
			if ctx.Err() != nil || c < 2 || uint64(c) >= uint64(bs.ClusterCount)+2 || seen[c] {
				return b
			}
			seen[c] = true
			b.clusters = append(b.clusters, c)
			if remaining > bs.ClusterSize {
				next, err := ReadFATEntry(s.reader, bs, base, c)
				if err != nil {
					return b
				}
				c = next
			}
		}
		b.invalid = false
		return b
	}
	return nil
}

func (b *AllocationBitmap) CheckDeleted(ctx context.Context, r io.ReaderAt, bs *BootSector, base int64, e DirEntry, chain []uint32) error {
	if b == nil || !e.IsDeleted {
		return nil
	}
	if b.invalid {
		return fmt.Errorf("exFAT 分配位图损坏，不能确认已删除文件的簇归属")
	}
	page := make([]byte, min(64<<10, bs.ClusterSize))
	var start, end int64
	count := 1 + (e.FileSize-1)/bs.ClusterSize
	for i := int64(0); i < count; i++ {
		c := int64(e.FirstCluster) + i
		if !e.NoFatChain {
			if i >= int64(len(chain)) {
				return io.ErrUnexpectedEOF
			}
			c = int64(chain[i])
		}
		index := (c - 2) / 8
		if c < 2 || index >= b.length {
			return fmt.Errorf("exFAT 位图索引越界")
		}
		if index < start || index >= end {
			if err := ctx.Err(); err != nil {
				return err
			}
			start = index - index%int64(len(page))
			end = min(b.length, start+int64(len(page)))
			offset := bs.ClusterToByteOffset(b.clusters[start/bs.ClusterSize], base) + start%bs.ClusterSize
			n, err := r.ReadAt(page[:end-start], offset)
			if err != nil || int64(n) != end-start {
				return fmt.Errorf("exFAT 分配位图读取失败")
			}
		}
		if page[index-start]&(1<<((c-2)%8)) != 0 {
			return fmt.Errorf("exFAT 已删除文件的簇 %d 已重新分配，停止读取", c)
		}
	}
	return nil
}
