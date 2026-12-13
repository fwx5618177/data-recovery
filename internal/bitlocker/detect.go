// Package bitlocker 检测 Windows BitLocker 加密卷的存在与元数据。
//
// **重要：本实现只检测、不解密**。
//
// BitLocker 完整解密涉及：
//   - VMK (Volume Master Key) 的多种 protector：TPM、recovery password (48 位数字)、
//     password、smart card、startup key、auto-unlock 等
//   - VMK → FVEK (Full Volume Encryption Key) 的密钥链
//   - AES-XTS-128（Win 10+）/ AES-CBC + diffuser（旧版）解密
//   - sector-by-sector 解密（每扇区独立）
//
// 这是 dislocker（C，约 10k 行）/ R-Studio / DMDE 商业版才有的功能，纯 Go 实现需要
// 数周专门工程。本工具的合理定位：
//   - 帮用户**看见** BitLocker 卷的存在（避免"我盘上明明有数据但工具说没东西"的迷惑）
//   - 解析卷头元数据（version、sector size、recovery key GUID 等）让用户/取证人员有判断依据
//   - 明确指引用户用专门工具继续：dislocker / R-Studio / Windows Recovery 工具
//
// 后续要补完整解密，参考 dislocker 的实现是最稳的路径。
package bitlocker

import (
	"encoding/binary"
	"fmt"
	"io"

	"data-recovery/internal/disk"
)

// BitLocker 卷头特征：jump (3 bytes) + OEM ID。
// OEM ID 在偏移 3-10，固定 "-FVE-FS-"（含两个连字符），8 字节。
//
// Windows 8 之后的 BitLocker To Go (FAT32 上的 BitLocker) 也用相同 OEM ID。
const fveOEMID = "-FVE-FS-"

// Volume 表示一个被识别为 BitLocker 加密的卷
type Volume struct {
	Offset            int64  // 卷在磁盘上的起始字节偏移
	OEMID             string // 应为 "-FVE-FS-"
	BytesPerSector    uint16
	SectorsPerCluster uint8
	TotalSectors      int64
	// FVE 特定字段（从 boot sector 偏移 176-183 处读取，BitLocker 自定义区）
	FVEMetaBlockOffset1 int64 // 第一个 FVE metadata 块偏移（按字节）
	FVEMetaBlockOffset2 int64 // 第二个备份
	FVEMetaBlockOffset3 int64 // 第三个备份
}

// Detect 在给定 offset 处尝试识别 BitLocker 卷。
// 不是 BitLocker 时返回 nil + nil error；其他错误（IO 失败）返回 nil + error。
func Detect(reader disk.DiskReader, offset int64) (*Volume, error) {
	buf := make([]byte, 512)
	n, err := reader.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("读取扇区失败: %w", err)
	}
	if n < 512 {
		return nil, io.ErrUnexpectedEOF
	}
	return parseHeader(buf, offset), nil
}

func parseHeader(buf []byte, offset int64) *Volume {

	// 校验 boot signature
	if binary.LittleEndian.Uint16(buf[510:512]) != 0xAA55 {
		return nil
	}

	// 校验 OEM ID
	if string(buf[3:11]) != fveOEMID {
		return nil
	}

	v := &Volume{
		Offset:            offset,
		OEMID:             fveOEMID,
		BytesPerSector:    binary.LittleEndian.Uint16(buf[11:13]),
		SectorsPerCluster: buf[13],
		TotalSectors:      int64(binary.LittleEndian.Uint64(buf[40:48])),
	}

	// 合理性校验
	if v.BytesPerSector == 0 || v.BytesPerSector > 4096 {
		return nil // 异常，不是合法 BitLocker
	}

	// FVE metadata block 偏移（boot sector 偏移 176/184/192，每个 8 字节，sector 单位）
	// Win 7+ 的 BitLocker 在这三个位置存有冗余元数据
	if len(buf) >= 200 {
		blk1 := int64(binary.LittleEndian.Uint64(buf[176:184]))
		blk2 := int64(binary.LittleEndian.Uint64(buf[184:192]))
		blk3 := int64(binary.LittleEndian.Uint64(buf[192:200]))
		v.FVEMetaBlockOffset1 = blk1 * int64(v.BytesPerSector)
		v.FVEMetaBlockOffset2 = blk2 * int64(v.BytesPerSector)
		v.FVEMetaBlockOffset3 = blk3 * int64(v.BytesPerSector)
	}

	return v
}

// Scanner 用全盘扫描方式定位所有 BitLocker 卷（支持已删除分区表的场景）
type Scanner struct {
	reader disk.DiskReader
}

func NewScanner(reader disk.DiskReader) *Scanner {
	return &Scanner{reader: reader}
}

// FindVolumesFast 只在"可能位置"做几次 Detect：
//   - offset 0（整盘即一个 BitLocker 卷的最常见情况）
//   - GPT 分区表（如果在，LBA 1）里列出来的每个分区起始
//   - MBR 分区表（LBA 0 最后 64 字节）里列出来的每个分区起始
//
// 复杂度 O(分区数)，通常只读几个扇区；适合 UI 启动时批量扫所有盘。
// 全盘 brute-force（处理已删除分区表场景）应改用 FindVolumes，
// 由用户显式触发（比如"深度扫描"菜单），不放在启动路径里。
func (s *Scanner) FindVolumesFast() ([]*Volume, error) {
	size, err := s.reader.Size()
	if err != nil {
		return nil, err
	}
	first := make([]byte, 512)
	if err := readFull(s.reader, first, 0); err != nil {
		return nil, err
	}
	var out []*Volume
	if v := parseHeader(first, 0); v != nil {
		return []*Volume{v}, nil
	}

	sector := int64(s.reader.SectorSize())
	if sector < 512 {
		sector = 512
	}
	var offsets []int64
	if size >= sector+512 {
		hdr := make([]byte, 512)
		if err := readFull(s.reader, hdr, sector); err != nil {
			return nil, err
		}
		if string(hdr[:8]) == "EFI PART" {
			offsets, err = readGPTPartitionOffsets(s.reader, hdr, size, sector)
			if err != nil {
				return nil, err
			}
		}
	}
	if first[510] == 0x55 && first[511] == 0xAA {
		for i := 0; i < 4; i++ {
			ent := first[446+i*16 : 446+(i+1)*16]
			// A protective MBR points to the GPT header, not an encrypted volume.
			if ent[4] == 0 || ent[4] == 0xEE {
				continue
			}
			lba := int64(binary.LittleEndian.Uint32(ent[8:12]))
			if lba == 0 || lba > (size-512)/sector {
				continue
			}
			offsets = append(offsets, lba*sector)
		}
	}
	seen := make(map[int64]bool)
	for _, off := range offsets {
		if seen[off] {
			continue
		}
		seen[off] = true
		v, err := Detect(s.reader, off)
		if err != nil {
			return out, fmt.Errorf("读取分区头 @%d: %w", off, err)
		}
		if v != nil {
			out = append(out, v)
		}
	}
	return out, nil
}

func readFull(reader disk.DiskReader, buf []byte, off int64) error {
	n, err := reader.ReadAt(buf, off)
	if err != nil && !(err == io.EOF && n == len(buf)) {
		return fmt.Errorf("读取偏移 %d: %w", off, err)
	}
	if n != len(buf) {
		return fmt.Errorf("读取偏移 %d: %w", off, io.ErrUnexpectedEOF)
	}
	return nil
}

func readGPTPartitionOffsets(reader disk.DiskReader, hdr []byte, size, sector int64) ([]int64, error) {
	lba := binary.LittleEndian.Uint64(hdr[72:80])
	count := int64(binary.LittleEndian.Uint32(hdr[80:84]))
	width := int64(binary.LittleEndian.Uint32(hdr[84:88]))
	if count == 0 || count > 8192 || width < 128 || width > 4096 || count*width > 1<<20 || count*width > size || lba < 2 || lba > uint64((size-count*width)/sector) {
		return nil, fmt.Errorf("GPT 分区表范围无效")
	}
	tbl := make([]byte, count*width)
	if err := readFull(reader, tbl, int64(lba)*sector); err != nil {
		return nil, err
	}
	var offs []int64
	for i := int64(0); i < count*width; i += width {
		ent := tbl[i : i+width]
		if [16]byte(ent) == ([16]byte{}) {
			continue
		}
		start := binary.LittleEndian.Uint64(ent[32:40])
		if start == 0 || start > uint64((size-512)/sector) {
			return nil, fmt.Errorf("GPT 分区起点超出范围")
		}
		offs = append(offs, int64(start)*sector)
	}
	return offs, nil
}

// FindVolumes explicitly examines every 512-byte aligned boot sector. A read
// failure stops detection and preserves any earlier matches alongside the error.
func (s *Scanner) FindVolumes() ([]*Volume, error) {
	size, err := s.reader.Size()
	if err != nil {
		return nil, err
	}
	if size < 512 {
		return nil, io.ErrUnexpectedEOF
	}
	buf := make([]byte, 4<<20)
	var out []*Volume
	for off := int64(0); off < size; {
		chunk := buf
		if size-off < int64(len(buf)) {
			chunk = buf[:size-off]
		}
		if err := readFull(s.reader, chunk, off); err != nil {
			return out, err
		}
		for i := 0; i+512 <= len(chunk); i += 512 {
			if string(chunk[i+3:i+11]) == fveOEMID {
				if v := parseHeader(chunk[i:i+512], off+int64(i)); v != nil {
					out = append(out, v)
				}
			}
		}
		off += int64(len(chunk))
	}
	return out, nil
}
