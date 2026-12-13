package ntfs

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"data-recovery/internal/disk"
)

// $UsnJrnl ($J 流) 是 NTFS Update Sequence Number Journal —— 系统记录"每个文件
// 发生了什么变化"的日志，含 create / delete / rename / data overwrite 等。
//
// 对数据恢复的关键价值：**找回已删除文件的原始文件名**。即使 MFT entry 已经被覆盖，
// USN journal 里仍保留"文件 X 在 yyyy-mm-dd 被删除，原名 abc.jpg"的事件。
//
// USN_RECORD_V2 字段（Microsoft 文档 winioctl.h）：
//
//	+0x00  RecordLength       uint32  本记录字节数（含 self + 末尾 4 字节对齐填充）
//	+0x04  MajorVersion       uint16  = 2
//	+0x06  MinorVersion       uint16  = 0
//	+0x08  FileReferenceNumber       uint64  目标文件的 MFT 引用
//	+0x10  ParentFileReferenceNumber uint64  父目录的 MFT 引用
//	+0x18  Usn                int64   本记录在 journal 里的偏移
//	+0x20  TimeStamp          int64   Windows FILETIME（100ns 自 1601-01-01 UTC）
//	+0x28  Reason             uint32  USN_REASON_* 位标志（删除 / 重命名 / 数据修改）
//	+0x2C  SourceInfo         uint32
//	+0x30  SecurityId         uint32
//	+0x34  FileAttributes     uint32
//	+0x38  FileNameLength     uint16  字节数（不是 UTF-16 unit 数）
//	+0x3A  FileNameOffset     uint16  从 record 起点算
//	+0x3C  FileName           UTF-16LE 变长

// USN_REASON_* 位标志 — 我们关注的几个
const (
	UsnReasonDataOverwrite      uint32 = 0x00000001
	UsnReasonDataExtend         uint32 = 0x00000002
	UsnReasonDataTruncation     uint32 = 0x00000004
	UsnReasonNamedDataOverwrite uint32 = 0x00000010
	UsnReasonFileCreate         uint32 = 0x00000100
	UsnReasonFileDelete         uint32 = 0x00000200
	UsnReasonRenameOldName      uint32 = 0x00001000
	UsnReasonRenameNewName      uint32 = 0x00002000
	UsnReasonClose              uint32 = 0x80000000
)

// USNRecord 是解析后的单条 journal 记录。
type USNRecord struct {
	RecordLength        uint32
	MajorVersion        uint16
	MinorVersion        uint16
	FileReference       uint64 // MFT 编号 + sequence（低 48 位是编号，高 16 位 sequence）
	ParentFileReference uint64
	FileID128           [16]byte // V3 and V4 identifiers are opaque bytes.
	ParentID128         [16]byte
	RemainingExtents    uint32
	Extents             []USNExtent
	SourceInfo          uint32
	SecurityID          uint32
	Usn                 int64
	TimeStamp           time.Time
	Reason              uint32
	FileAttributes      uint32
	FileName            string // UTF-16 解码后的文件名
}

// IsDeletion reports the delete reason. A V4 record has no filename or time.
func (r *USNRecord) IsDeletion() bool {
	return r.Reason&UsnReasonFileDelete != 0
}

// IsRename 是否是重命名（旧名 / 新名两条 record 都会有；用 RENAME_OLD_NAME 配合
// 用户找"重命名前的原名"）
func (r *USNRecord) IsRename() bool {
	return r.Reason&(UsnReasonRenameOldName|UsnReasonRenameNewName) != 0
}

// MFTEntryNumber 抽出 FileReference 的低 48 位（MFT entry 编号本身）
func (r *USNRecord) MFTEntryNumber() int64 {
	if r.MajorVersion >= 3 {
		return -1
	}
	return int64(r.FileReference & 0x0000FFFFFFFFFFFF)
}

type USNExtent struct{ Offset, Length int64 }

type USNStats struct {
	V2          int            `json:"v2"`
	V3          int            `json:"v3"`
	V4          int            `json:"v4"`
	Extents     int            `json:"extents"`
	Invalid     int            `json:"invalid"`
	Unsupported map[uint16]int `json:"unsupported,omitempty"`
}

// ParseUSNJournal keeps the tolerant, in-order API used by the scanner.
func ParseUSNJournal(data []byte) ([]USNRecord, error) {
	var out []USNRecord
	walkJournal(data, func(r USNRecord) { out = append(out, r) })
	return out, nil
}

// Skip unknown versions using only their common header. A record with a
// damaged length cannot establish the next record's boundary, so stop there.
func walkJournal(data []byte, visit func(USNRecord)) USNStats {
	var stats USNStats
	for len(data) >= 4 {
		n := binary.LittleEndian.Uint32(data)
		if n == 0 {
			data = data[min(8, len(data)):]
			continue
		}
		if n < 8 || uint64(n) > uint64(len(data)) {
			stats.Invalid++
			break
		}
		b := data[:n]
		data = data[n:]
		v := binary.LittleEndian.Uint16(b[4:])
		if v < 2 || v > 4 {
			if stats.Unsupported == nil {
				stats.Unsupported = map[uint16]int{}
			}
			stats.Unsupported[v]++
			continue
		}
		r := USNRecord{RecordLength: n, MajorVersion: v, MinorVersion: binary.LittleEndian.Uint16(b[6:])}
		if !r.decode(b) {
			stats.Invalid++
			continue
		}
		switch v {
		case 2:
			stats.V2++
		case 3:
			stats.V3++
		case 4:
			stats.V4++
			stats.Extents += len(r.Extents)
		}
		visit(r)
	}
	return stats
}

// Layouts from winioctl.h. V2 and V3 share the same named-record tail,
// starting at different positions after the two file IDs.
func (r *USNRecord) decode(b []byte) bool {
	u16, u32, u64 := binary.LittleEndian.Uint16, binary.LittleEndian.Uint32, binary.LittleEndian.Uint64
	base := 24
	if r.MajorVersion == 2 {
		if len(b) < 60 {
			return false
		}
		r.FileReference, r.ParentFileReference = u64(b[8:]), u64(b[16:])
	} else {
		if len(b) < 64 {
			return false
		}
		copy(r.FileID128[:], b[8:24])
		copy(r.ParentID128[:], b[24:40])
		base = 40
	}
	r.Usn = int64(u64(b[base:]))
	if r.MajorVersion == 4 {
		r.Reason, r.SourceInfo = u32(b[48:]), u32(b[52:])
		r.RemainingExtents = u32(b[56:])
		count, stride := int(u16(b[60:])), int(u16(b[62:]))
		if stride < 16 || count > (len(b)-64)/stride {
			return false
		}
		r.Extents = make([]USNExtent, count)
		for i := range r.Extents {
			extent := b[64+i*stride:]
			off, size := int64(u64(extent)), int64(u64(extent[8:]))
			if off < 0 || size <= 0 || off > math.MaxInt64-size {
				return false
			}
			r.Extents[i] = USNExtent{Offset: off, Length: size}
		}
		return true
	}
	if len(b) < base+36 {
		return false
	}
	ft := u64(b[base+8:])
	if ft > 0 {
		// Convert seconds separately to avoid overflowing nanoseconds.
		r.TimeStamp = time.Unix(int64(ft/10000000)-11644473600, int64(ft%10000000)*100).UTC()
		if r.TimeStamp.Year() > 9999 {
			return false
		}
	}
	r.Reason, r.SourceInfo = u32(b[base+16:]), u32(b[base+20:])
	r.SecurityID, r.FileAttributes = u32(b[base+24:]), u32(b[base+28:])
	size, off := int(u16(b[base+32:])), int(u16(b[base+34:]))
	if off < base+36 || off%2 != 0 || size%2 != 0 || off > len(b)-size {
		return false
	}
	r.FileName = decodeUTF16LE(b[off : off+size])
	return true
}

// DeletedFileEvent 是"找回的已删除文件名"事件，给上层友好展示。
type DeletedFileEvent struct {
	Version     uint16
	FileID128   string    `json:"FileID128,omitempty"`
	ParentID128 string    `json:"ParentID128,omitempty"`
	FileName    string    // 文件名（不含路径）
	MFTEntry    int64     // 所在 MFT entry 编号（如果 entry 已被覆盖，提示给用户）
	ParentMFT   int64     // 父目录 MFT entry
	DeletedAt   time.Time // 删除时刻
	WasRenamed  bool      // 在删除前是否被重命名过（重命名前的原名要看更早的 RENAME_OLD_NAME 记录）
}

// FindUSNJournalEntry 在已经枚举过的 MFT entries 里找 $UsnJrnl 文件的主 entry。
//
// $UsnJrnl 文件的 NTFS 路径是 \$Extend\$UsnJrnl，含两个 ADS：
//   - $J     真正的 journal 数据（可能极大，sparse）
//   - $Max   元数据（最大字节数 / next USN 等）
//
// 返回 nil 表示卷上没启用 USN journal 或扫描没枚举到 $Extend 目录。
func FindUSNJournalEntry(entries []*MFTEntry) *MFTEntry {
	for _, e := range entries {
		if e == nil || e.FileName != "$UsnJrnl" {
			continue
		}
		// ScanMFT omits system entries 0–23. The parent reference to
		// $Extend (entry 11) survives even when the full path is missing.
		if !e.IsDeleted && (e.ParentEntry == 11 || strings.Contains(e.FullPath, "$Extend")) {
			return e
		}
	}
	return nil
}

// ReadUSNJournalStream 读 $UsnJrnl 的 $J ADS 流字节内容。
//
// Skip sparse runs. The limit and len(result) count actual journal
// bytes inspected. A partial read returns its prefix AND the read error.
func ReadUSNJournalStream(reader disk.DiskReader, boot *BootSector, entry *MFTEntry, maxBytes int64) ([]byte, error) {
	if entry == nil {
		return nil, fmt.Errorf("nil $UsnJrnl entry")
	}
	if boot == nil {
		return nil, fmt.Errorf("nil boot sector")
	}

	var jStream *ADSStream
	for i := range entry.AlternateStreams {
		if entry.AlternateStreams[i].Name == "$J" {
			jStream = &entry.AlternateStreams[i]
			break
		}
	}
	if jStream == nil {
		return nil, fmt.Errorf("$UsnJrnl 没有 $J 流")
	}

	if maxBytes <= 0 {
		maxBytes = 256 * 1024 * 1024
	}

	if jStream.IsResident {
		return jStream.ResidentData[:min(int64(len(jStream.ResidentData)), maxBytes)], nil
	}
	clusterBytes := int64(boot.BytesPerSector) * int64(boot.SectorsPerCluster)
	if clusterBytes <= 0 || boot.MFTCluster < 0 || boot.MFTCluster > boot.MFTOffset/clusterBytes || jStream.Size < 0 {
		return nil, fmt.Errorf("USN 物理位置无效")
	}
	base := boot.MFTOffset - boot.MFTCluster*clusterBytes
	if jStream.Size > 0 && len(jStream.DataRuns) == 0 {
		return nil, fmt.Errorf("$J 缺少数据运行")
	}
	// Leave real offsets unmodified while skipping unallocated leading clusters.
	var out []byte
	chunk := make([]byte, min(maxBytes, int64(1<<20)))
	var logical int64
	for _, dr := range jStream.DataRuns {
		if int64(len(out)) >= maxBytes || (jStream.Size > 0 && logical >= jStream.Size) {
			break
		}
		if dr.ClusterCount < 1 || dr.ClusterCount > (math.MaxInt64-logical)/clusterBytes {
			return out, fmt.Errorf("USN 数据运行长度无效")
		}
		left := dr.ClusterCount * clusterBytes
		if jStream.Size > 0 {
			left = min(left, jStream.Size-logical)
		}
		logical += left
		if dr.Sparse {
			continue
		}
		if dr.ClusterOffset < 0 || dr.ClusterOffset > (math.MaxInt64-base-left)/clusterBytes {
			return out, fmt.Errorf("USN 数据运行超出范围")
		}
		readOff := base + dr.ClusterOffset*clusterBytes
		for left > 0 && int64(len(out)) < maxBytes {
			w := min(left, int64(len(chunk)), maxBytes-int64(len(out)))
			n, err := reader.ReadAt(chunk[:w], readOff)
			if n < 0 || int64(n) > w {
				return out, fmt.Errorf("USN 读取长度无效")
			}
			out = append(out, chunk[:n]...)
			if err != nil && !(err == io.EOF && int64(n) == w) {
				return out, fmt.Errorf("USN 读取偏移 %d: %w", readOff, err)
			}
			if int64(n) != w {
				return out, io.ErrUnexpectedEOF
			}
			readOff += int64(n)
			left -= int64(n)
		}
	}
	if int64(len(out)) < maxBytes && logical < jStream.Size {
		return out, io.ErrUnexpectedEOF
	}
	return out, nil
}

// ScanDeletedFileNames 是给上层用的"一键找删除文件名"快捷方法。
//
// 流程：
//  1. 在 entries 里找 $UsnJrnl
//  2. 读它的 $J 流（最多 maxBytes，避免巨大 journal 拖慢）
//  3. ParseUSNJournal → ExtractDeletedFiles
func ScanDeletedFileNames(reader disk.DiskReader, boot *BootSector, entries []*MFTEntry, maxBytes int64) ([]DeletedFileEvent, error) {
	jrnlEntry := FindUSNJournalEntry(entries)
	if jrnlEntry == nil {
		return nil, nil // 没 journal，返回空清单
	}
	data, err := ReadUSNJournalStream(reader, boot, jrnlEntry, maxBytes)
	if err != nil || len(data) == 0 {
		return nil, err
	}
	events, _ := DeletedEvents(data)
	return events, nil
}

// DeletedEvents keeps only matching names, avoiding a second, full journal
// allocation on large volumes. V4 entries contribute extent counts only.
func DeletedEvents(data []byte) ([]DeletedFileEvent, USNStats) {
	collector := deletionCollector{seen: map[string]bool{}}
	stats := walkJournal(data, collector.add)
	return collector.events, stats
}

func ExtractDeletedFiles(records []USNRecord) []DeletedFileEvent {
	collector := deletionCollector{seen: map[string]bool{}}
	for _, r := range records {
		collector.add(r)
	}
	return collector.events
}

type deletionCollector struct {
	events []DeletedFileEvent
	seen   map[string]bool
}

func (d *deletionCollector) add(r USNRecord) {
	if !r.IsDeletion() || r.FileName == "" || r.MajorVersion >= 4 {
		return
	}
	event := DeletedFileEvent{
		Version:    r.MajorVersion,
		FileName:   r.FileName,
		MFTEntry:   r.MFTEntryNumber(),
		ParentMFT:  int64(r.ParentFileReference & 0x0000FFFFFFFFFFFF),
		DeletedAt:  r.TimeStamp,
		WasRenamed: r.IsRename(),
	}
	key := fmt.Sprintf("2/%d/%s", r.FileReference, r.FileName)
	if r.MajorVersion == 3 {
		event.ParentMFT = -1
		event.FileID128 = hex.EncodeToString(r.FileID128[:])
		event.ParentID128 = hex.EncodeToString(r.ParentID128[:])
		key = "3/" + event.FileID128 + "/" + r.FileName
	}
	if d.seen[key] {
		return
	}
	d.seen[key] = true
	d.events = append(d.events, event)
}
