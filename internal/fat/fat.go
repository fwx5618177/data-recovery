package fat

import (
	"encoding/binary"
	"fmt"
	"io"

	"data-recovery/internal/disk"
)

// ReadFATEntry 读 cluster 对应的 FAT 条目。
// 不同 FAT 变体条目宽度不同：
//
//	FAT12: 1.5 字节/条目（两个 cluster 共享 3 字节，低/高 nibble 编码）
//	FAT16: 2 字节/条目
//	FAT32: 4 字节/条目，低 28 位有效
//
// 返回值已统一成 uint32；FAT12 / FAT16 的 EOC / BAD 值会映射到 FAT32 的常量便于上层统一判断。
func ReadFATEntry(
	reader disk.DiskReader,
	bs *BootSector,
	partitionOffset int64,
	cluster uint32,
) (uint32, error) {
	if bs == nil || cluster < 2 || uint64(cluster) >= uint64(bs.ClusterCount)+2 {
		return 0, fmt.Errorf("cluster %d 无效（保留）", cluster)
	}

	fatStart := partitionOffset + int64(bs.FirstFATSector)*int64(bs.BytesPerSector)

	if bs.FATSize > 0 {
		var end int64
		switch bs.FSType {
		case TypeFAT12:
			end = int64(cluster)*3/2 + 2
		case TypeFAT16:
			end = (int64(cluster) + 1) * 2
		case TypeFAT32:
			end = (int64(cluster) + 1) * 4
		}
		if end > int64(bs.FATSize)*int64(bs.BytesPerSector) {
			return 0, fmt.Errorf("簇 %d 的条目超出 FAT 表", cluster)
		}
	}
	switch bs.FSType {
	case TypeFAT32:
		buf := make([]byte, 4)
		n, err := reader.ReadAt(buf, fatStart+int64(cluster)*4)
		if n != len(buf) {
			return 0, io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		raw := binary.LittleEndian.Uint32(buf) & 0x0FFFFFFF // 低 28 位
		if raw >= 0x0ffffff8 {
			return FatEntryEOC, nil
		}
		return raw, nil

	case TypeFAT16:
		buf := make([]byte, 2)
		n, err := reader.ReadAt(buf, fatStart+int64(cluster)*2)
		if n != len(buf) {
			return 0, io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		raw := uint32(binary.LittleEndian.Uint16(buf))
		// FAT16 EOC = 0xFFF8-0xFFFF；BAD = 0xFFF7；低于 0xFFF0 都当有效指针
		if raw >= 0xFFF8 {
			return 0x0FFFFFFF, nil // 统一成 FAT32 EOC
		}
		if raw == 0xFFF7 {
			return 0x0FFFFFF7, nil // 统一成 FAT32 BAD
		}
		return raw, nil

	case TypeFAT12:
		// 1.5 字节每条目：byte offset = cluster * 3 / 2
		off := int64(cluster) * 3 / 2
		buf := make([]byte, 2)
		n, err := reader.ReadAt(buf, fatStart+off)
		if n != len(buf) {
			return 0, io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		val := uint32(binary.LittleEndian.Uint16(buf))
		if cluster&1 == 1 {
			val >>= 4
		} else {
			val &= 0x0FFF
		}
		if val >= 0xFF8 {
			return 0x0FFFFFFF, nil
		}
		if val == 0xFF7 {
			return 0x0FFFFFF7, nil
		}
		return val, nil

	default:
		return 0, fmt.Errorf("未知 FAT 类型")
	}
}

// FatEntryEOC / FatEntryBad 是统一的 "End Of Chain" / "BAD" 判定值（FAT32 宽度）
const (
	FatEntryEOC uint32 = 0x0FFFFFFF
	FatEntryBad uint32 = 0x0FFFFFF7
)

// FollowFATChain 沿 FAT 链走，返回完整 cluster 列表。
// 和 exfat.FollowFATChain 同思路：环检测 / 长度上限 / 越界校验 / BAD 视为链终止。
func FollowFATChain(
	reader disk.DiskReader,
	bs *BootSector,
	partitionOffset int64,
	firstCluster uint32,
) ([]uint32, error) {
	if firstCluster < 2 {
		return nil, fmt.Errorf("firstCluster %d 无效", firstCluster)
	}
	maxLen := int(bs.ClusterCount) + 2
	if maxLen <= 0 || maxLen > 8_000_000 {
		maxLen = 8_000_000
	}

	visited := make(map[uint32]bool, 64)
	chain := make([]uint32, 0, 64)
	current := firstCluster
	for i := 0; i < maxLen; i++ {
		if current < 2 || uint64(current) >= uint64(bs.ClusterCount)+2 {
			return chain, fmt.Errorf("FAT 链越界 cluster=%d (i=%d)", current, i)
		}
		if visited[current] {
			return chain, fmt.Errorf("FAT 链检测到环 @cluster=%d", current)
		}
		visited[current] = true
		chain = append(chain, current)

		next, err := ReadFATEntry(reader, bs, partitionOffset, current)
		if err != nil {
			return chain, err
		}
		if next == FatEntryEOC {
			return chain, nil
		}
		if next == FatEntryBad {
			return chain, fmt.Errorf("FAT 链在 cluster=%d 遇到 BAD", current)
		}
		current = next
	}
	return chain, fmt.Errorf("FAT 链超过长度上限 %d", maxLen)
}

// FileClusterList 根据 entry 给出完整 cluster 列表（已截断到 fileSize 所需数量）。
// FAT 家族没有 exFAT 那种"NoFatChain"标志——任何文件都要走 FAT 链。
func FileClusterList(
	reader disk.DiskReader,
	bs *BootSector,
	partitionOffset int64,
	entry *DirEntry,
) ([]uint32, error) {
	chain, _, err := PlanClusters(reader, bs, partitionOffset, entry)
	return chain, err
}

// PlanClusters returns an inferred extent only if every cluster of a deleted
// file is marked free. An allocated prefix, loop, bad cluster or short read
// must never be extended with unrelated bytes.
func PlanClusters(reader disk.DiskReader, bs *BootSector, base int64, entry *DirEntry) ([]uint32, bool, error) {
	if bs == nil || entry == nil || entry.FileSize <= 0 || bs.ClusterSize == 0 || entry.FirstCluster < 2 {
		return nil, false, fmt.Errorf("无效的 FAT 文件范围")
	}
	n := 1 + (entry.FileSize-1)/int64(bs.ClusterSize)
	if n > int64(bs.ClusterCount) || n > 8_000_000 {
		return nil, false, fmt.Errorf("文件簇数超限")
	}
	first, err := ReadFATEntry(reader, bs, base, entry.FirstCluster)
	if err != nil {
		return nil, false, err
	}
	if first != 0 {
		chain, err := FollowFATChain(reader, bs, base, entry.FirstCluster)
		if err != nil {
			return nil, false, err
		}
		if int64(len(chain)) < n {
			return nil, false, fmt.Errorf("FAT 链过短，未读取链外数据")
		}
		return chain[:n], false, nil
	}
	if !entry.IsDeleted || int64(entry.FirstCluster)+n > int64(bs.ClusterCount)+2 {
		return nil, false, fmt.Errorf("FAT 链缺失或范围越界")
	}
	clusters := make([]uint32, n)
	cache := &fatWindow{DiskReader: reader, start: -1, buf: make([]byte, 64<<10)}
	for i := range clusters {
		c := entry.FirstCluster + uint32(i)
		val, err := ReadFATEntry(cache, bs, base, c)
		if err != nil {
			return nil, false, err
		}
		if val != 0 {
			return nil, false, fmt.Errorf("簇 %d 已分配或损坏，停止推断已删除文件", c)
		}
		clusters[i] = c
	}
	return clusters, n > 1, nil
}

// Coalesce consecutive FAT lookups on USB media, including FAT12 entries
// that straddle a window. An incomplete lookup still fails closed.
type fatWindow struct {
	disk.DiskReader
	start int64
	buf   []byte
	n     int
}

func (w *fatWindow) ReadAt(p []byte, off int64) (int, error) {
	if w.start < 0 || off < w.start || off-w.start > int64(w.n-len(p)) {
		w.start = off
		n, err := w.DiskReader.ReadAt(w.buf, off)
		if err != nil && err != io.EOF {
			return 0, err
		}
		w.n = n
	}
	if w.n < len(p) {
		return 0, io.ErrUnexpectedEOF
	}
	return copy(p, w.buf[off-w.start:]), nil
}
