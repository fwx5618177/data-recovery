package recovery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"data-recovery/internal/android"
	"data-recovery/internal/btrfs"
	"data-recovery/internal/disk"

	"data-recovery/internal/ext4"
	"data-recovery/internal/fat"
	"data-recovery/internal/ntfs"
	"data-recovery/internal/signature"
	"data-recovery/internal/types"
)

// writer.go 与 engine.go 同属 recovery 包，共享 engine.go 中定义的 logger 变量。

// 业界（PhotoRec 等）普遍做法：单个分类目录下文件过多会严重拖慢文件系统；
// 按每 500 个文件切一个 batch 子目录，兼顾浏览体验与文件系统性能。
const carverBatchSize = 500

// LowConfidenceThreshold 低于该置信度的雕刻文件改写到 _low_confidence/，
// 避免污染主恢复目录。NTFS 文件不受该阈值影响。
const LowConfidenceThreshold = 0.5

// SafeWriter 安全文件写入器 — 确保恢复的文件正确写入磁盘
type SafeWriter struct {
	photoBytes    []byte
	photoVerified bool
	preparedTail  *pendingPhoto
	inferred      bool
	root          *os.Root
	archive       *android.EntryStream
	ctx           context.Context
	preview       io.Writer
	seenHashes    map[string]string
	reader        disk.DiskReader
	outputDir     string
	bufSize       int // 写入缓冲大小，默认 4MB

	// sigDB 用于写入前的 magic-bytes 复查，保证扩展名与内容一致
	sigDB *signature.SignatureDB

	// carver 每个 (category, confidence_tier) 的计数器，用于 batch_NNN 分桶
	batchMu      sync.Mutex
	batchCounter map[string]int
}

// PartialWriteError 表示数据不足，临时文件将被丢弃，目标路径不受影响。
type PartialWriteError struct {
	OutputPath string
	Expected   int64
	Written    int64
}

func (e *PartialWriteError) Error() string {
	return fmt.Sprintf(
		"文件仅恢复了部分内容: %s（期望 %d 字节，实际 %d 字节）",
		e.OutputPath,
		e.Expected,
		e.Written,
	)
}

// NewSafeWriter 创建安全文件写入器
func NewSafeWriter(reader disk.DiskReader, outputDir string) *SafeWriter {
	return &SafeWriter{
		reader:       reader,
		outputDir:    outputDir,
		bufSize:      4 * 1024 * 1024, // 4MB
		sigDB:        signature.NewSignatureDB(),
		batchCounter: make(map[string]int),
	}
}

// WriteFile 写出按特征识别的连续文件。首段通过签名检查后才开始写入。
func (w *SafeWriter) WriteFile(file *types.RecoveredFile, path string) error {
	if file == nil {
		return fmt.Errorf("雕刻文件无效")
	}
	return w.output(file, path, file.Size, w.carvedStream(file, nil))
}

func (w *SafeWriter) carvedStream(file *types.RecoveredFile, capture *[]byte) func(io.Writer) error {
	return func(out io.Writer) error {
		if file == nil || file.Size <= 0 || file.Offset < 0 || w.reader == nil {
			return fmt.Errorf("雕刻文件或读取器无效")
		}

		buf := make([]byte, min(file.Size, int64(w.bufSize)))
		n, err := w.reader.ReadAt(buf, file.Offset)
		if err != nil && !(err == io.EOF && n == len(buf)) {
			return err
		}
		if n != len(buf) {
			return io.ErrUnexpectedEOF
		}
		if err := w.verifyMagicBytes(file, buf); err != nil {
			return err
		}
		if _, err := out.Write(buf); err != nil {
			return err
		}
		if capture != nil && int64(n) == file.Size {
			*capture = buf[:n]
		}
		return streamRange(out, w.reader, file.Offset+int64(n), file.Size-int64(n), false, buf)
	}
}

// WriteNTFSFile 使用 NTFS MFT 条目的 DataRuns 恢复文件
//
// 对于 NTFS 恢复的文件，数据可能分散在多个 DataRun 中，
// 需要依次从每个 run 读取并拼接完整文件。
func (w *SafeWriter) WriteNTFSFile(
	file *types.RecoveredFile,
	entry *ntfs.MFTEntry,
	boot *ntfs.BootSector,
	partitionOffset int64,
	outputPath string,
) error {
	if file == nil || entry == nil || boot == nil {
		return fmt.Errorf("参数无效: file=%v, entry=%v, boot=%v", file != nil, entry != nil, boot != nil)
	}

	if entry.IsResident && len(entry.ResidentData) > 0 {
		data := entry.ResidentData
		if file.Size > 0 && file.Size < int64(len(data)) {
			data = data[:file.Size]
		}
		return w.writeBytes(file, outputPath, data, file.Size)
	}

	if len(entry.DataRuns) == 0 {
		// 没有 DataRuns 也没有驻留数据 —— 无数据可恢复
		// 不能回退到按 Offset 读取，因为 file.Offset 只指向第一段，碎片文件会导出错误数据
		return fmt.Errorf("NTFS 文件 %q 缺少 DataRuns 且无驻留数据，无法安全恢复", file.FileName)
	}

	// NTFS 压缩文件走单独路径 —— 从 DataRuns 读到的是 LZNT1 压缩后的字节，
	// 不解压直接复制出来用户根本打不开
	if entry.IsCompressed && entry.CompressionUnitClusters > 0 {
		return w.writeCompressedNTFSFile(file, entry, boot, partitionOffset, outputPath)
	}

	bytesPerCluster := int64(boot.BytesPerSector) * int64(boot.SectorsPerCluster)
	if bytesPerCluster <= 0 || file.Size <= 0 {
		return fmt.Errorf("NTFS 文件长度或簇大小无效")
	}
	return w.output(file, outputPath, file.Size, func(out io.Writer) error {
		buf := make([]byte, min(file.Size, int64(w.bufSize)))
		remaining := file.Size
		for _, run := range entry.DataRuns {
			if remaining == 0 {
				break
			}
			length := min(run.ClusterCount*bytesPerCluster, remaining)
			offset := partitionOffset + run.ClusterOffset*bytesPerCluster
			if run.Sparse {
				offset = 0
			}
			if err := streamRange(out, w.reader, offset, length, run.Sparse, buf); err != nil {
				return fmt.Errorf("NTFS DataRun: %w", err)
			}
			remaining -= length
		}
		return nil
	})
}

// GenerateOutputPath 生成输出文件路径。
//
// 目录结构（遵循 PhotoRec / R-Studio 的主流做法）：
//
//	<baseDir>/
//	├── ntfs/<原路径>/<原名>.<原扩展名>          // 元数据驱动恢复，保留目录树与时间戳
//	└── <来源>/                                  // 如 fat、exfat、carver
//	    ├── <category>/batch_NNN/<name>.<ext>    // 正常置信度
//	    └── _low_confidence/<category>/batch_NNN/<name>.<ext>
//
// 已显式移除 .bin 兜底：雕刻来源没有合法扩展名时返回错误让上层跳过。
func (w *SafeWriter) GenerateOutputPath(file *types.RecoveredFile, baseDir string) (string, error) {
	if file == nil {
		return "", fmt.Errorf("文件信息为空")
	}

	// The source is part of the provenance. Never route FAT, ext or other
	// metadata-derived files through the signature-only "carver" folder.
	switch file.Source {
	case "ntfs":
		return resolveConflict(filepath.Join(baseDir, "ntfs", buildNTFSRelativePath(file))), nil
	case "carver", "fat", "exfat", "ext", "apfs", "hfsplus", "btrfs":
	default:
		if !isFileSource(file.Source) {
			return "", fmt.Errorf("来源 %q 不支持恢复", file.Source)
		}
	}

	// carver 分支：没有合法扩展名就拒绝写出，避免 .bin 等垃圾文件
	ext := strings.ToLower(strings.TrimSpace(file.Extension))
	if ext == "" && file.Source == "carver" {
		return "", fmt.Errorf("雕刻来源文件缺少扩展名，拒绝落地: id=%s offset=0x%x", file.ID, file.Offset)
	}

	fileName := strings.TrimSpace(file.FileName)
	if fileName == "" {
		// 理论上 carver/engine.go 已经生成了名字，这里只是兜底，
		// 仍然使用带偏移的规范格式，不给 FILE_<offset> 之类占位名。
		fileName = fmt.Sprintf("%s_0x%x.%s", ext, file.Offset, ext)
	}

	// 低置信度 / 未通过验证：单独放 _low_confidence/ 目录，避免污染主输出
	confBucket := "normal"
	if !file.IsValid || file.Confidence < LowConfidenceThreshold {
		confBucket = "low"
	}

	fileName = sanitizeFilename(fileName)
	cat := categoryToDir(file.Category)
	batchNo := w.nextBatchNo(file.Source+"/"+confBucket, cat)
	batchDir := fmt.Sprintf("batch_%03d", batchNo)

	var fullPath string
	if confBucket == "low" {
		fullPath = filepath.Join(baseDir, file.Source, "_low_confidence", cat, batchDir, fileName)
	} else {
		fullPath = filepath.Join(baseDir, file.Source, cat, batchDir, fileName)
	}

	return resolveConflict(fullPath), nil
}

// nextBatchNo 为给定 (confBucket, category) 选一个当前未满 carverBatchSize 的批次号。
// 并发安全：内部持锁计数。
func (w *SafeWriter) nextBatchNo(confBucket, cat string) int {
	w.batchMu.Lock()
	defer w.batchMu.Unlock()

	if w.batchCounter == nil {
		w.batchCounter = make(map[string]int)
	}

	key := confBucket + "/" + cat
	count := w.batchCounter[key]
	batchNo := count/carverBatchSize + 1
	w.batchCounter[key] = count + 1
	return batchNo
}

func (w *SafeWriter) WriteFATFile(file *types.RecoveredFile, clusters []uint32, boot *fat.BootSector, base int64, path string) error {
	if boot == nil || file == nil {
		return fmt.Errorf("缺少 FAT 启动扇区或文件")
	}
	return w.writeClusters(file, path, clusters, int64(boot.ClusterSize), base, file.Size, boot.ClusterToByteOffset)
}

func (w *SafeWriter) writeClusters(file *types.RecoveredFile, path string, clusters []uint32, clusterSize, base, valid int64, offset func(uint32, int64) int64) error {
	if file == nil || file.Size <= 0 || clusterSize <= 0 || len(clusters) == 0 {
		return fmt.Errorf("文件或簇列表无效")
	}
	return w.output(file, path, file.Size, func(out io.Writer) error {
		buf := make([]byte, min(file.Size, clusterSize, int64(w.bufSize)))
		remaining := valid
		for _, c := range clusters {
			if remaining == 0 {
				break
			}
			n := min(clusterSize, remaining)
			if err := streamRange(out, w.reader, offset(c, base), n, false, buf); err != nil {
				return fmt.Errorf("读取簇 %d 失败: %w", c, err)
			}
			remaining -= n
		}
		if remaining != 0 {
			return io.ErrUnexpectedEOF
		}
		return streamRange(out, nil, 0, file.Size-valid, true, buf)
	})
}

// writeCompressedNTFSFile 按压缩单元解码。损坏的单元不能作为稀疏洞处理。
func (w *SafeWriter) writeCompressedNTFSFile(
	file *types.RecoveredFile,
	entry *ntfs.MFTEntry,
	boot *ntfs.BootSector,
	partitionOffset int64,
	outputPath string,
) error {
	bytesPerCluster := int64(boot.BytesPerSector) * int64(boot.SectorsPerCluster)
	unitBytes := int64(entry.CompressionUnitClusters) * bytesPerCluster
	if unitBytes <= 0 {
		return fmt.Errorf("compression unit 大小无效")
	}

	if unitBytes > 64<<20 || file.Size <= 0 {
		return fmt.Errorf("NTFS 压缩参数异常")
	}
	return w.output(file, outputPath, file.Size, func(out io.Writer) error {
		raw := make([]byte, unitBytes)
		var filled, allocated int64
		remaining := file.Size
		flush := func() error {
			var plain []byte
			switch {
			case allocated == 0:
				clear(raw)
				plain = raw[:filled]
			case allocated == filled:
				plain = raw[:filled]
			default:
				var err error
				plain, err = ntfs.DecompressLZNT1(raw[:allocated])
				if err != nil {
					return fmt.Errorf("LZNT1 解压失败: %w", err)
				}
			}
			n := min(remaining, filled)
			if int64(len(plain)) < n {
				return fmt.Errorf("NTFS 压缩单元长度不足: %w", io.ErrUnexpectedEOF)
			}
			if _, err := out.Write(plain[:n]); err != nil {
				return err
			}
			remaining -= n
			allocated, filled = 0, 0
			return nil
		}
		for _, run := range entry.DataRuns {
			left := run.ClusterCount * bytesPerCluster
			offset := partitionOffset + run.ClusterOffset*bytesPerCluster
			for left > 0 && remaining > 0 {
				n := min(left, unitBytes-filled)
				if !run.Sparse {
					if allocated != filled {
						return fmt.Errorf("NTFS 压缩单元的稀疏段次序异常")
					}
					if _, err := io.ReadFull(io.NewSectionReader(w.reader, offset, n), raw[filled:filled+n]); err != nil {
						return err
					}
					allocated += n
				}
				offset += n
				left -= n
				filled += n
				if filled == unitBytes {
					if err := flush(); err != nil {
						return err
					}
				}
			}
			if remaining == 0 {
				return nil
			}
		}
		if filled > 0 {
			return flush()
		}
		return nil
	})
}

func (w *SafeWriter) WriteEXTFile(file *types.RecoveredFile, ranges []ext4.PhysicalRange, sb *ext4.SuperBlock, path string) error {
	if file == nil || file.Size <= 0 || sb == nil || len(ranges) == 0 {
		return fmt.Errorf("ext 文件范围无效")
	}
	return w.output(file, path, file.Size, func(out io.Writer) error {
		var pos int64
		buf := make([]byte, min(file.Size, int64(w.bufSize)))
		for _, r := range ranges {
			if pos == file.Size {
				break
			}
			start := int64(r.LogicalBlock) * sb.BlockSize
			if start < pos || start >= file.Size {
				return fmt.Errorf("ext 逻辑范围异常")
			}
			if start > pos {
				if err := streamRange(out, nil, 0, start-pos, true, buf); err != nil {
					return err
				}
			}
			n := min(int64(r.Length)*sb.BlockSize, file.Size-start)
			if err := streamRange(out, w.reader, sb.BlockToByteOffset(r.PhysicalBlock), n, r.PhysicalBlock == 0, buf); err != nil {
				return err
			}
			pos = start + n
		}
		return nil
	})
}

// WriteBtrfsFile 只对预分配与显式 sparse 段填零。解压、映射和短读错误均阻止发布。
func (w *SafeWriter) WriteBtrfsFile(file *types.RecoveredFile, source *btrfs.FSTreeFile, sb *btrfs.ExtendedSuperblock, catalog *btrfs.ChunkCatalog, volStart int64, path string) error {
	if file == nil || file.Size < 0 || source == nil || sb == nil {
		return fmt.Errorf("btrfs 文件参数无效")
	}
	return w.output(file, path, file.Size, func(out io.Writer) error {
		buf := make([]byte, min(file.Size, int64(w.bufSize)))
		var pos int64
		for _, ext := range source.Extents {
			if pos == file.Size {
				break
			}
			if ext.FileOffset != uint64(pos) {
				return fmt.Errorf("btrfs 文件偏移不连续 @%d", pos)
			}
			n := min(uint64(file.Size-pos), ext.Length)
			if n == 0 {
				continue
			}
			if err := w.streamBtrfsExtent(out, ext, n, volStart, catalog, buf); err != nil {
				return fmt.Errorf("btrfs extent @%d: %w", pos, err)
			}
			pos += int64(n)
		}
		return nil
	})
}

func (w *SafeWriter) streamBtrfsExtent(out io.Writer, ext btrfs.FSExtent, length uint64, base int64, catalog *btrfs.ChunkCatalog, buf []byte) error {
	raw := ext.InlineData
	if !ext.IsInline {
		if ext.IsPrealloc || ext.DiskLogical == 0 {
			return streamRange(out, nil, 0, int64(length), true, buf)
		}
		if catalog == nil || w.reader == nil {
			return fmt.Errorf("磁盘读取器或 chunk catalog 不可用")
		}
		physical, err := catalog.MapLogical(ext.DiskLogical)
		if err != nil {
			return err
		}
		if ext.Compression == btrfs.BTRFS_COMPRESSION_NONE {
			return streamRange(out, w.reader, base+physical+int64(ext.ExtentOffset), int64(length), false, buf)
		}
		if ext.DiskNumBytes == 0 || ext.DiskNumBytes > 256<<20 {
			return fmt.Errorf("压缩段长度异常")
		}
		raw = make([]byte, ext.DiskNumBytes)
		if _, err := io.ReadFull(io.NewSectionReader(w.reader, base+physical, int64(len(raw))), raw); err != nil {
			return err
		}
	}
	if length > 256<<20 || ext.ExtentOffset > 256<<20 {
		return fmt.Errorf("解压范围异常")
	}
	data, err := btrfs.DecompressExtent(raw, ext.Compression, length, ext.ExtentOffset)
	if err != nil {
		return err
	}
	if uint64(len(data)) != length {
		return io.ErrUnexpectedEOF
	}
	_, err = out.Write(data)
	return err
}

// ===================== 辅助函数 =====================

// windowsReservedNames Windows 保留文件名（不区分大小写，不含扩展名形式也保留）
// 参考 https://learn.microsoft.com/en-us/windows/win32/fileio/naming-a-file
var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM0": true, "COM1": true, "COM2": true, "COM3": true, "COM4": true,
	"COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT0": true, "LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true,
	"LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// sanitizeFilename 跨平台安全的文件名清洗。
//
// 处理：
//  1. Windows 非法字符 < > : " / \ | ? * 替换为 _
//  2. 控制字符（C0 0x00-0x1F / DEL 0x7F / C1 0x80-0x9F）去掉
//  3. Unicode NFC 归一（macOS NFD → NFC，避免跨平台文件名不一致）
//  4. 过滤 BiDi override（U+202A..U+202E / U+2066..U+2069）和零宽字符
//     （防"evil.exe.pdf" 因 U+202E 在资源管理器显示成 "fdp.exe.live"）
//  5. Windows 保留名（CON/PRN/AUX/NUL/COM1-9/LPT1-9）前缀加 _
//  6. 首尾空格和点去掉（Windows 建目录会报错）
//  7. 长度限制：**按 rune 数而非 byte**，默认 200 字符（中文 UTF-8 每字符 3 字节，
//     原按 byte 限 200 只能装 66 个汉字 → 改按 rune 装 200 个汉字）
//  8. 空结果用 "unnamed" 兜底
func sanitizeFilename(name string) string {
	if name == "" {
		return "unnamed"
	}

	// 1. NFC 归一（macOS NFD 合成到 NFC）
	name = norm.NFC.String(name)

	// 2. 替换 Windows 非法字符
	name = reIllegalWinChars.ReplaceAllString(name, "_")

	// 3. 按 rune 过滤控制字符 + bidi override + zero-width + 非法 UTF-8 字节
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r == utf8.RuneError: // 非法 UTF-8 序列被 range 替换为 FFFD
			continue
		case r < 0x20, r == 0x7F: // C0 控制 + DEL
			continue
		case r >= 0x80 && r <= 0x9F: // C1 控制
			continue
		case r >= 0x202A && r <= 0x202E: // LRE/RLE/PDF/LRO/RLO (bidi override)
			continue
		case r >= 0x2066 && r <= 0x2069: // LRI/RLI/FSI/PDI
			continue
		case r == 0x200B, r == 0x200C, r == 0x200D, r == 0xFEFF: // zero-width + BOM
			continue
		}
		b.WriteRune(r)
	}
	result := b.String()

	// 4. 首尾空格和点
	result = strings.TrimSpace(result)
	result = strings.Trim(result, ".")

	// 5. 按 rune 限长 200
	const maxRunes = 200
	if utf8.RuneCountInString(result) > maxRunes {
		ext := filepath.Ext(result) // ext 都是 ASCII，rune=byte
		base := strings.TrimSuffix(result, ext)
		baseRunes := []rune(base)
		keep := maxRunes - utf8.RuneCountInString(ext)
		if keep < 1 {
			keep = 1
		}
		if keep > len(baseRunes) {
			keep = len(baseRunes)
		}
		result = string(baseRunes[:keep]) + ext
	}

	// 6. Windows 保留名
	noExt := strings.TrimSuffix(result, filepath.Ext(result))
	if windowsReservedNames[strings.ToUpper(noExt)] {
		result = "_" + result
	}

	if result == "" {
		return "unnamed"
	}
	return result
}

// 预编译一次；Windows 非法字符 + 各 OS 下全部保守过滤
var reIllegalWinChars = regexp.MustCompile(`[<>:"/\\|?*]`)

func buildNTFSRelativePath(file *types.RecoveredFile) string {
	rawPath := strings.TrimSpace(file.OriginalPath)
	if rawPath == "" {
		return fallbackRecoveredName(file)
	}

	rawPath = strings.ReplaceAll(rawPath, "\\", "/")
	parts := strings.Split(rawPath, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "." || part == ".." {
			continue
		}

		cleanParts = append(cleanParts, sanitizeFilename(part))
	}

	if len(cleanParts) == 0 {
		return fallbackRecoveredName(file)
	}

	if len(cleanParts[len(cleanParts)-1]) == 0 {
		cleanParts[len(cleanParts)-1] = fallbackRecoveredName(file)
	}

	return filepath.Join(cleanParts...)
}

// fallbackRecoveredName 仅用于 NTFS OriginalPath 被清洗干净后的兜底。
// NTFS 文件一定有 FileName（MFT 保证），因此不再给出 .bin 这种通用扩展名。
func fallbackRecoveredName(file *types.RecoveredFile) string {
	if file != nil && file.FileName != "" {
		return sanitizeFilename(file.FileName)
	}

	// NTFS 路径不应走到这里；若真发生，用 recovered_<offset> 避免捏造扩展名
	var offset int64
	if file != nil {
		offset = file.Offset
	}
	return fmt.Sprintf("recovered_0x%x", offset)
}

// verifyMagicBytes 读取文件头 N 字节，与扩展名对应的签名做匹配。
// 仅对 carver 来源启用：NTFS 文件走 MFT 恢复，数据片段不一定是完整文件。
//
// 返回 nil 表示内容与声明扩展名一致（或签名库里没这个扩展名，跳过校验）。
func (w *SafeWriter) verifyMagicBytes(file *types.RecoveredFile, head []byte) error {
	if file == nil || w.sigDB == nil {
		return nil
	}
	if file.Source != "carver" {
		return nil
	}

	ext := strings.ToLower(strings.TrimSpace(file.Extension))
	if ext == "" {
		return fmt.Errorf("扩展名为空")
	}

	sig := w.sigDB.ByExtension(ext)
	if sig == nil || len(sig.Headers) == 0 {
		// 容器类子扩展名（docx/xlsx/wav/avi 等）依赖底层 zip/riff 已经在 carver 细分过，
		// 这里没有直接签名也认为可接受，不做误拦。
		return nil
	}

	for _, header := range sig.Headers {
		if len(head) >= len(header) && bytes.Equal(head[:len(header)], header) {
			return nil
		}
	}
	return fmt.Errorf("magic-bytes 与扩展名 .%s 不匹配 (前 %d 字节: %x)",
		ext, minInt(len(head), 16), head[:minInt(len(head), 16)])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// applyTimestamps 把 MFT 中记录的 CreatedTime / ModifiedTime 写回落盘文件。
// 失败只记日志不报错 —— 时间戳恢复失败不应影响数据恢复本身。
func applyTimestamps(chtimes func(string, time.Time, time.Time) error, path string, file *types.RecoveredFile) {
	if file == nil {
		return
	}
	// 仅 NTFS 路径有可靠时间戳；carver 文件没有原始元数据
	if file.Source != "ntfs" {
		return
	}

	var atime, mtime time.Time
	if file.ModifiedTime != nil {
		mtime = *file.ModifiedTime
	}
	if file.CreatedTime != nil {
		atime = *file.CreatedTime
	}
	if atime.IsZero() && mtime.IsZero() {
		return
	}
	if atime.IsZero() {
		atime = mtime
	}
	if mtime.IsZero() {
		mtime = atime
	}

	if err := chtimes(path, atime, mtime); err != nil {
		logger.Debug("恢复文件时间戳失败", "path", path, "err", err)
	}
}

// resolveConflict 处理文件名冲突
// 如果文件已存在，在文件名后添加 _1, _2... 后缀
func resolveConflict(path string) string {
	// 如果文件不存在，直接返回
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return path
	}

	dir := filepath.Dir(path)
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(filepath.Base(path), ext)

	// 最多尝试 10000 次
	for i := 1; i <= 10000; i++ {
		newName := fmt.Sprintf("%s_%d%s", base, i, ext)
		newPath := filepath.Join(dir, newName)
		if _, err := os.Lstat(newPath); os.IsNotExist(err) {
			return newPath
		}
	}

	// 极端情况：10000 次都冲突，使用时间戳
	logger.Warn("文件名冲突超过 10000 次", "path", path)
	newName := fmt.Sprintf("%s_%d%s", base, os.Getpid(), ext)
	return filepath.Join(dir, newName)
}

// categoryToDir 将文件分类映射到子目录名
func categoryToDir(category types.FileCategory) string {
	switch category {
	case types.CategoryImage:
		return "images"
	case types.CategoryDocument:
		return "documents"
	case types.CategoryVideo:
		return "videos"
	case types.CategoryAudio:
		return "audio"
	case types.CategoryArchive:
		return "archives"
	case types.CategoryDatabase:
		return "databases"
	default:
		return "other"
	}
}

// fileSHA256 计算文件的 SHA256 哈希值
func fileSHA256(root *os.Root, path string) ([]byte, error) {
	f, err := root.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, fmt.Errorf("计算 SHA256 失败: %w", err)
	}

	return h.Sum(nil), nil
}

// sha256Equal 比较两个 SHA256 哈希值是否相等
func sha256Equal(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
