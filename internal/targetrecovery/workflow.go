package targetrecovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/recovery"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

type Outcome struct {
	Output    string                   `json:"output"`
	Manifest  string                   `json:"manifest"`
	Selection string                   `json:"selection"`
	Selected  []string                 `json:"selected"`
	Digest    string                   `json:"digest"`
	Summary   *recovery.RecoveryResult `json:"summary,omitempty"`
}

func sourcePath(path string) (string, error) {
	if strings.TrimSpace(path) == "" || strings.Contains(path, "://") {
		return "", errors.New("请明确指定镜像或设备路径")
	}
	if disk.IsDevicePath(path) {
		return path, validateDevice(path)
	}
	if len(path) == 2 && path[1] == ':' {
		return "", errors.New("请在界面选择对应卷或具体镜像，不能仅指定盘符")
	}
	p, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("镜像必须为普通文件")
	}
	return p, nil
}

func destination(source, output string) (string, error) {
	if strings.TrimSpace(output) == "" || disk.IsDevicePath(output) {
		return "", errors.New("请指定独立的新输出位置")
	}
	p, err := filepath.Abs(output)
	if err != nil {
		return "", err
	}
	if err = disk.ValidateOutputPath(source, filepath.Dir(p)); err != nil {
		return "", err
	}
	if fi, err := os.Stat(filepath.Dir(p)); err != nil || !fi.IsDir() {
		return "", errors.New("输出父目录不存在")
	}
	if _, err = os.Lstat(p); !os.IsNotExist(err) {
		return "", errors.New("目标已存在或无法核对，请选择新位置")
	}
	return p, nil
}

// Scan performs a full scan of exactly one caller-authorized source, saves the
// native report and returns a review. No recovery is started by this operation.
func Scan(ctx context.Context, source, reportPath string, q Query) (*Review, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, err := q.normalized()
	if err != nil {
		return nil, err
	}
	source, err = sourcePath(source)
	if err != nil {
		return nil, err
	}
	reportPath, err = destination(source, reportPath)
	if err != nil {
		return nil, err
	}
	result, fp, err := scanWithIdentity(ctx, source)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if result == nil || fp == "" {
		return nil, errors.New("无法确认扫描结果或来源指纹")
	}
	report := Report{ScanResult: result, DrivePath: source, SourceFingerprint: fp, Mode: string(types.ScanFull), Completed: true}
	if err = WriteReport(reportPath, report); err != nil {
		return nil, err
	}
	return Find(ctx, reportPath, q)
}

// Release live filesystem indexes before loading the persisted report.
func scanWithIdentity(ctx context.Context, source string) (*types.ScanResult, string, error) {
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	var stop func() bool
	var fp string
	cb := recovery.ScanCallbacks{
		OnRegistered: func() { stop = context.AfterFunc(ctx, engine.Stop) },
		OnSourceFingerprint: func(value string, e error) error {
			if e != nil {
				return e
			}
			fp = value
			return ctx.Err()
		},
	}
	result, err := scanSource(source, engine, cb)
	if stop != nil {
		stop()
	}
	return result, fp, err
}

func scanSource(source string, engine *recovery.Engine, cb recovery.ScanCallbacks) (*types.ScanResult, error) {
	if disk.IsDevicePath(source) {
		return engine.Scan(source, types.ScanFull, cb)
	}
	original, err := os.Lstat(source)
	if err != nil {
		return nil, err
	}
	base := disk.NewCheckedImageReader(source, func(_ *os.File, info os.FileInfo) error {
		if !info.Mode().IsRegular() || !os.SameFile(original, info) || original.Size() != info.Size() || !original.ModTime().Equal(info.ModTime()) {
			return errors.New("镜像在打开前已变更")
		}
		return nil
	})
	if err = disk.OpenWithTimeout(base, 5*time.Second); err != nil {
		return nil, err
	}
	defer base.Close()
	reader := disk.NewResilientReader(disk.NewTimeoutReader(base, 0), int64(base.SectorSize()), 0)
	return engine.ScanWithReader(reader, types.ScanFull, cb)
}

// Both body inspection and recovery may access only the displayed selection.
// A fresh report load verifies filters, source, candidate evidence and IDs.
func selectReviewed(ctx context.Context, reportPath string, q Query, source, digest string, ids []string) (*Review, []Candidate, *session.Snapshot, error) {
	if len(ids) == 0 || len(ids) > maxPerGroup*2 || digest == "" || source == "" {
		return nil, nil, nil, errors.New("需要来源、审核摘要和明确选择的候选 ID")
	}
	review, d, err := reviewReport(ctx, reportPath, q)
	if err != nil {
		return nil, nil, nil, err
	}
	if review.Digest != digest {
		return nil, nil, nil, errors.New("报告、条件或候选已变化，请重新核对")
	}
	source, err = sourcePath(source)
	if err != nil {
		return nil, nil, nil, err
	}
	if source != review.Source {
		return nil, nil, nil, errors.New("来源与审核报告不符")
	}
	visible := map[string]Candidate{}
	for _, group := range [][]Candidate{review.Matches, review.Alternatives} {
		for _, c := range group {
			visible[c.ID] = c
		}
	}
	selected := make([]Candidate, 0, len(ids))
	requested := map[string]bool{}
	for _, id := range ids {
		candidate, ok := visible[id]
		if !ok || requested[id] || id == "" {
			return nil, nil, nil, errors.New("存在未展示、重复或不可恢复的文件 ID")
		}
		requested[id] = true
		selected = append(selected, candidate)
	}
	snap := d.snapshot
	files := make([]*types.RecoveredFile, 0, len(ids))
	for _, f := range snap.Files {
		if requested[f.ID] {
			files = append(files, f)
		}
	}
	snap.Files = files
	return review, selected, snap, nil
}

// Recover never accepts a wildcard or defaults to all candidates. Both the
// source and the digest of the reviewed results must be supplied independently.
func Recover(ctx context.Context, reportPath string, q Query, source, digest string, ids []string, output string) (*Outcome, error) {
	review, selected, snap, err := selectReviewed(ctx, reportPath, q, source, digest, ids)
	if err != nil {
		return nil, err
	}
	source = review.Source
	output, err = destination(source, output)
	if err != nil {
		return nil, err
	}
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	if err = engine.RestoreSelection(ctx, snap); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = disk.ValidateOutputPath(source, output); err != nil {
		return nil, err
	}
	root, err := createNewDirectory(output)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	audit := struct {
		Schema       string      `json:"schema"`
		SelectedAt   time.Time   `json:"selectedAt"`
		Source       string      `json:"source"`
		Fingerprint  string      `json:"fingerprint"`
		ReportSHA256 string      `json:"reportSHA256"`
		Digest       string      `json:"digest"`
		Query        Query       `json:"query"`
		Selected     []Candidate `json:"selected"`
	}{"data-recovery.selection/v1", time.Now().UTC(), source, review.Fingerprint, review.ReportSHA256, digest, review.Query, selected}
	f, err := root.OpenFile("selection.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if err = json.NewEncoder(f).Encode(audit); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	outcome := &Outcome{Output: output, Digest: digest, Selected: slices.Clone(ids), Selection: filepath.Join(output, "selection.json")}
	result, err := engine.RecoverInto(ctx, ids, root)
	if result != nil {
		outcome.Summary = result
		outcome.Manifest = result.ManifestPath
		if err == nil && (result.Succeeded != len(ids) || result.ManifestPath == "") {
			err = fmt.Errorf("已恢复 %d / %d 项，请核对恢复清单", result.Succeeded, len(ids))
		}
	}
	if err == nil && result == nil {
		err = errors.New("缺少恢复结果")
	}
	return outcome, err
}

func createNewDirectory(path string) (*os.Root, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := filepath.Base(path)
	if err = parent.Mkdir(name, 0700); err != nil {
		return nil, err
	}
	info, err := parent.Lstat(name)
	if err != nil || !info.IsDir() {
		return nil, errors.New("恢复目录无效")
	}
	// Open by absolute name so manifest and same-disk checks refer to the
	// real destination, then compare with the parent-relative creation.
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	current, pathErr := os.Lstat(path)
	if err != nil || pathErr != nil || !os.SameFile(info, opened) || !os.SameFile(opened, current) {
		_ = root.Close()
		return nil, errors.New("恢复目录已替换")
	}
	return root, nil
}
