// Package targetrecovery narrows a saved scan to reviewable candidates and
// recovers only explicitly selected IDs from a matching source.
package targetrecovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/safefile"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

// Diagnostics is optional. Older reports did not record bad-sector samples
// or encrypted-reader counters; absence must not be reported as zero errors.
type Diagnostics struct {
	BadSectorCount int              `json:"badSectorCount"`
	BadSectors     []disk.BadSector `json:"badSectors"`
	Truncated      bool             `json:"truncated"`
	EncryptedCache *disk.CacheStats `json:"encryptedCache"`
}

type Report struct {
	*types.ScanResult
	DrivePath         string       `json:"drivePath"`
	SourceFingerprint string       `json:"sourceFingerprint"`
	Mode              string       `json:"mode"`
	Forensic          bool         `json:"includeDeletedPartitions,omitempty"`
	Completed         bool         `json:"completed"`
	Diagnostics       *Diagnostics `json:"diagnostics,omitempty"`
}

type dataset struct {
	snapshot        *session.Snapshot
	metrics         types.ScanResult
	diagnostics     *Diagnostics
	skipped, filled int64
	sha             string
}

type ReportDetails struct {
	Snapshot    *session.Snapshot
	SHA256      string
	Metrics     types.ScanResult
	Diagnostics *Diagnostics
}

// ReadReportDetails streams files only once and computes the digest of the
// exact bytes parsed. It never opens the source named in an untrusted report.
func ReadReportDetails(ctx context.Context, path string) (*ReportDetails, error) {
	d, err := load(ctx, path)
	if err != nil {
		return nil, err
	}
	return &ReportDetails{Snapshot: d.snapshot, SHA256: d.sha, Metrics: d.metrics, Diagnostics: d.diagnostics}, nil
}

// MatchSource requires the operator to name the same local image or device
// explicitly before using a report or checkpoint for any source I/O.
func MatchSource(input, recorded string) error {
	if !disk.IsDevicePath(input) && strings.HasPrefix(strings.ReplaceAll(input, "\\", "/"), "//") {
		return errors.New("请使用本地镜像或设备")
	}
	source, err := sourcePath(input)
	if err != nil || source != recorded {
		return errors.New("指定来源与扫描记录不一致或来源不可用")
	}
	return nil
}

// ReadReport accepts CLI reports and never opens the path named inside.
func ReadReport(path string) (*session.Snapshot, error) {
	d, err := load(context.Background(), path)
	if err != nil {
		return nil, err
	}
	return d.snapshot, nil
}

func readFiles(ctx context.Context, dec *json.Decoder, report *session.Snapshot) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		return nil
	} // older empty reports encode a nil slice
	if tok != json.Delim('[') {
		return errors.New("扫描文件列表无效")
	}
	for dec.More() {
		if err = ctx.Err(); err != nil {
			return err
		}
		var file *types.RecoveredFile
		if err = dec.Decode(&file); err != nil {
			return err
		}
		report.Files = append(report.Files, file)
	}
	_, err = dec.Token()
	return err
}

// Decode exactly the report produced by scan. In particular, a duplicate
// source, mode or files property must never silently override a prior value.
func load(ctx context.Context, path string) (*dataset, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if disk.IsDevicePath(path) || strings.HasPrefix(strings.ReplaceAll(path, "\\", "/"), "//") {
		return nil, errors.New("请指定本地扫描报告")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("扫描报告必须为普通文件")
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("扫描报告来源变化")
	}
	h := sha256.New()
	dec := json.NewDecoder(io.TeeReader(f, h))
	dec.DisallowUnknownFields()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("扫描报告需要 JSON 对象")
	}
	var report session.Snapshot
	var metrics types.ScanResult
	var diagnostics *Diagnostics
	var extBirth bool
	fields := map[string]any{
		"drivePath": &report.DrivePath, "mode": &report.Mode, "sourceFingerprint": &report.SourceFingerprint,
		"includeDeletedPartitions": &report.IncludeDeletedPartitions, "completed": &report.Completed, "files": &report.Files, "extBirthTime": &extBirth,
		"stats": &metrics.Stats, "gaps": &metrics.Gaps, "skippedBytes": &metrics.SkippedBytes, "zeroFilledBytes": &metrics.ZeroFilledBytes,
		"duration": &metrics.Duration, "totalScanned": &metrics.TotalScanned, "diagnostics": &diagnostics,
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := key.(string)
		if !ok || fields[name] == nil {
			return nil, fmt.Errorf("扫描报告有未知或重复字段 %q", name)
		}
		if name == "files" {
			// Decode one candidate at a time so the decoder need not buffer a
			// second copy of the entire file list.
			if err := readFiles(ctx, dec, &report); err != nil {
				return nil, err
			}
		} else if err := dec.Decode(fields[name]); err != nil {
			return nil, err
		}
		delete(fields, name)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, errors.New("扫描报告含多余数据")
	}
	if _, err := hex.DecodeString(report.SourceFingerprint); err != nil || len(report.SourceFingerprint) != 64 ||
		!report.Completed || fields["files"] != nil || (!disk.IsDevicePath(report.DrivePath) && !filepath.IsAbs(report.DrivePath)) {
		return nil, errors.New("报告缺少已完成的源盘身份记录，请重新扫描")
	}
	if report.Mode != "deep" && report.Mode != "quick" && report.Mode != "full" {
		return nil, errors.New("扫描报告模式无效")
	}
	seen := make(map[string]bool, len(report.Files))
	for _, f := range report.Files {
		if f == nil || f.ID == "" || f.Source == "" || seen[f.ID] {
			return nil, errors.New("扫描报告存在无效或重复的文件记录")
		}
		seen[f.ID] = true
	}
	end, err := f.Stat()
	if err != nil || end.Size() != opened.Size() || !end.ModTime().Equal(opened.ModTime()) {
		return nil, errors.New("扫描报告已变化")
	}
	// Previous ext reports used metadata change time for the creation field.
	if !extBirth {
		for _, file := range report.Files {
			if file.Source == "ext" {
				file.CreatedTime = nil
			}
		}
	}
	if diagnostics != nil && (len(diagnostics.BadSectors) > 1024 || diagnostics.BadSectorCount < len(diagnostics.BadSectors) || diagnostics.Truncated != (diagnostics.BadSectorCount > len(diagnostics.BadSectors))) {
		return nil, errors.New("扫描诊断计数不一致")
	}
	return &dataset{snapshot: &report, metrics: metrics, diagnostics: diagnostics, skipped: metrics.SkippedBytes, filled: metrics.ZeroFilledBytes, sha: hex.EncodeToString(h.Sum(nil))}, nil
}

func WriteReport(output string, report Report) error {
	if err := disk.ValidateOutputPath(report.DrivePath, filepath.Dir(output)); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(output))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(output)
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	var extBirth bool
	if report.ScanResult != nil {
		for _, file := range report.Files {
			if file != nil && file.Source == "ext" && file.CreatedTime != nil {
				extBirth = true
				break
			}
		}
	}
	payload := struct {
		Report
		ExtBirth bool `json:"extBirthTime,omitempty"`
	}{report, extBirth}
	if err = json.NewEncoder(f).Encode(payload); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = root.Remove(name)
	}
	return err
}
