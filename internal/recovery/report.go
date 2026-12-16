package recovery

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"data-recovery/internal/types"
)

// Shared by desktop and CLI exports. Keep formula protection on every field,
// including names and paths recovered from untrusted media.
func ImageCSVColumns() []string {
	return []string{"image_status", "image_detail", "copy_method", "copy_path", "copy_sha256", "copy_bytes"}
}

func (im *ImageResult) CSVRow(row []string) []string {
	if im == nil {
		row = append(row, make([]string, len(ImageCSVColumns()))...)
	} else {
		row = append(row, im.Status, im.Detail, im.Method, im.CopyPath, im.CopySHA256, strconv.FormatInt(im.CopyBytes, 10))
	}
	for i, cell := range row {
		text := strings.TrimSpace(cell)
		if len(text) > 0 && strings.ContainsAny(text[:1], "=+-@") || len(cell) > 0 && strings.ContainsAny(cell[:1], "\t\r\n") {
			row[i] = "'" + cell
		}
	}
	return row
}

// ExportReportCSV 把一次恢复的每文件记录写成 CSV 文件，便于用户事后核对。
// path 必须是用户可写的目录；真正的文件名由本函数决定，带时间戳避免覆盖。
// 返回最终落地的文件绝对路径。
func ExportReportCSV(records []*FileRecoveryRecord, dir string) (string, error) {
	if len(records) == 0 {
		return "", fmt.Errorf("没有可导出的恢复记录")
	}
	if dir == "" {
		return "", fmt.Errorf("导出目录为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建导出目录失败: %w", err)
	}

	filename := fmt.Sprintf("recovery-report-%s.csv", time.Now().Format("20060102-150405"))
	fullPath := resolveConflict(filepath.Join(dir, filename))

	f, err := os.OpenFile(fullPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", fmt.Errorf("创建报告文件失败: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = f.Close()
			_ = os.Remove(fullPath)
		}
	}()
	// UTF-8 BOM，让 Windows Excel 打开时中文不乱码
	if _, err := f.Write([]byte{0xEF, 0xBB, 0xBF}); err != nil {
		return "", fmt.Errorf("写入 BOM 失败: %w", err)
	}

	w := csv.NewWriter(f)

	header := []string{"file_id", "file_name", "category", "size_bytes", "size_human",
		"state", "output_path", "message", "duration_ms", "completed_at", "sha256"}
	header = append(header, ImageCSVColumns()...)
	if err := w.Write(header); err != nil {
		return "", fmt.Errorf("写入 CSV 头失败: %w", err)
	}

	for _, r := range records {
		row := []string{
			r.FileID,
			r.FileName,
			r.Category,
			strconv.FormatInt(r.Size, 10),
			r.SizeHuman,
			string(r.State),
			r.OutputPath,
			r.Message,
			strconv.FormatInt(r.DurationMs, 10),
			r.CompletedAt.Format(time.RFC3339), r.SHA256,
		}
		if err := w.Write(r.Image.CSVRow(row)); err != nil {
			return "", fmt.Errorf("写入 CSV 行失败: %w", err)
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return "", fmt.Errorf("CSV flush 失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	ok = true
	return fullPath, nil
}

// ManifestEntry 是 manifest.json 中每个文件的完整元数据记录。
//
// 字段比 CSV 报告更全，面向机读消费（外部取证脚本 / 回归对比 / 批量重扫）。
// 对齐 PhotoRec 的 photorec.log 与 R-Studio 的 recovery_report 的覆盖面。
type ManifestEntry struct {
	Image         *ImageResult      `json:"image,omitempty"`
	FileID        string            `json:"fileId"`
	FileName      string            `json:"fileName"`
	Extension     string            `json:"extension"`
	Category      string            `json:"category"`
	Source        string            `json:"source"` // ntfs / carver
	Size          int64             `json:"size"`
	SizeHuman     string            `json:"sizeHuman"`
	Offset        int64             `json:"offset"`
	OffsetHex     string            `json:"offsetHex"`
	Confidence    float64           `json:"confidence"`
	IsValid       bool              `json:"isValid"`
	ValidationMsg string            `json:"validationMsg,omitempty"`
	SHA256        string            `json:"sha256,omitempty"`
	OriginalPath  string            `json:"originalPath,omitempty"`
	IsDeleted     bool              `json:"isDeleted,omitempty"`
	CreatedTime   *time.Time        `json:"createdTime,omitempty"`
	ModifiedTime  *time.Time        `json:"modifiedTime,omitempty"`
	OutputPath    string            `json:"outputPath,omitempty"`
	State         FileRecoveryState `json:"state"`
	Message       string            `json:"message,omitempty"`
	CompletedAt   time.Time         `json:"completedAt"`
}

// Manifest 是 manifest.json 的顶层结构。
type Manifest struct {
	SchemaVersion string           `json:"schemaVersion"`
	GeneratedAt   time.Time        `json:"generatedAt"`
	Summary       ManifestSummary  `json:"summary"`
	Files         []*ManifestEntry `json:"files"`
}

// ManifestSummary 恢复结果的快速概览，便于脚本在不解析 files 的情况下判断成功率。
type ManifestSummary struct {
	Total      int `json:"total"`
	Success    int `json:"success"`
	Partial    int `json:"partial"`
	Failed     int `json:"failed"`
	Duplicates int `json:"duplicates"`
	Skipped    int `json:"skipped"`
}

// ExportManifestJSON 把每文件记录 + 原始 RecoveredFile 元数据合并成一份 manifest.json。
// 首次写入 manifest.json。后续任务保留原文件，在名称中附加递增序号。
// 返回最终 manifest 的绝对路径。
func ExportManifestJSON(records []*FileRecoveryRecord, files []*types.RecoveredFile, dir string) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("导出目录为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("创建导出目录失败: %w", err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	path, _, err := exportManifest(records, files, root)
	return path, err
}

func exportManifest(records []*FileRecoveryRecord, files []*types.RecoveredFile, root *os.Root) (string, string, error) {
	// 以 FileID 索引原始文件元数据
	fileByID := make(map[string]*types.RecoveredFile, len(files))
	for _, f := range files {
		if f == nil {
			continue
		}
		fileByID[f.ID] = f
	}

	entries := make([]*ManifestEntry, 0, len(records))
	summary := ManifestSummary{Total: len(records)}

	for _, r := range records {
		if r == nil {
			continue
		}

		entry := &ManifestEntry{
			Image:       r.Image,
			FileID:      r.FileID,
			FileName:    r.FileName,
			Category:    r.Category,
			Size:        r.Size,
			SizeHuman:   r.SizeHuman,
			State:       r.State,
			Message:     r.Message,
			OutputPath:  r.OutputPath,
			CompletedAt: r.CompletedAt,
		}

		if f := fileByID[r.FileID]; f != nil {
			entry.Extension = f.Extension
			entry.Source = f.Source
			entry.Offset = f.Offset
			entry.OffsetHex = fmt.Sprintf("0x%x", f.Offset)
			entry.Confidence = f.Confidence
			entry.IsValid = f.IsValid
			entry.ValidationMsg = f.ValidationMsg
			entry.SHA256 = f.SHA256
			entry.OriginalPath = f.OriginalPath
			entry.IsDeleted = f.IsDeleted
			entry.CreatedTime = f.CreatedTime
			entry.ModifiedTime = f.ModifiedTime
		}

		switch r.State {
		case RecoveryStateSuccess:
			summary.Success++
		case RecoveryStatePartial:
			summary.Partial++
		case RecoveryStateFailed:
			summary.Failed++
		case RecoveryStateSkipped:
			// 跨源去重与低置信度跳过都记在这里；从 Message 里可以进一步区分
			summary.Skipped++
			if r.Message != "" && containsCaseInsensitive(r.Message, "重复") {
				summary.Duplicates++
			}
		}

		entries = append(entries, entry)
	}

	manifest := Manifest{
		SchemaVersion: "1.0",
		GeneratedAt:   time.Now(),
		Summary:       summary,
		Files:         entries,
	}

	tmp := ".manifest-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", "", fmt.Errorf("创建 manifest 文件失败: %w", err)
	}
	defer func() { _ = root.Remove(tmp) }()
	defer f.Close()
	h := sha256.New()
	enc := json.NewEncoder(io.MultiWriter(f, h))
	enc.SetIndent("", "  ")
	if err := enc.Encode(manifest); err != nil {
		return "", "", fmt.Errorf("写入 manifest 失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", "", err
	}
	if err := f.Close(); err != nil {
		return "", "", err
	}
	digest := h.Sum(nil)
	name := "manifest.json"
	for i := 2; ; i++ {
		err := publishExclusive(root, tmp, name, digest)
		if err == nil {
			return filepath.Join(root.Name(), name), fmt.Sprintf("%x", digest), nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", fmt.Errorf("发布 manifest 失败: %w", err)
		}
		name = fmt.Sprintf("manifest-%d.json", i)
	}
}

// containsCaseInsensitive 判断 substr 是否以大小写不敏感方式出现在 s 中。
// 仅用于简单关键词识别（如"重复"），不做 Unicode 归一化。
func containsCaseInsensitive(s, substr string) bool {
	if len(substr) == 0 {
		return true
	}
	if len(s) < len(substr) {
		return false
	}
	// 对中文直接比较即可；这里主要处理英文大小写
	lower := []byte(s)
	target := []byte(substr)
	for i := range lower {
		if lower[i] >= 'A' && lower[i] <= 'Z' {
			lower[i] += 'a' - 'A'
		}
	}
	for i := range target {
		if target[i] >= 'A' && target[i] <= 'Z' {
			target[i] += 'a' - 'A'
		}
	}
	for i := 0; i+len(target) <= len(lower); i++ {
		match := true
		for j := range target {
			if lower[i+j] != target[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
