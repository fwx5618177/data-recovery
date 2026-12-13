package recovery

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/session"
	"data-recovery/internal/types"
)

// SourceFingerprint guards against a changed image or reused device path.
// This is a bounded identity check, not a forensic hash of the entire medium.
func SourceFingerprint(path string) (string, error) {
	r, err := openSessionSource(path)
	if err != nil {
		return "", err
	}
	defer r.Close()
	return fingerprint(r)
}

func openSessionSource(path string) (disk.DiskReader, error) {
	if path == "" || strings.Contains(path, "://") {
		return nil, fmt.Errorf("会话需要重新连接或解锁原始数据源")
	}
	r := disk.NewReader(path)
	if err := disk.OpenWithTimeout(r, 5*time.Second); err != nil {
		return nil, err
	}
	return disk.NewTimeoutReader(r, 0), nil
}

func fingerprint(r disk.DiskReader) (string, error) {
	size, err := r.Size()
	if err != nil {
		return "", err
	}
	if size <= 0 {
		return "", fmt.Errorf("无法验证空数据源")
	}
	h := sha256.New()
	fmt.Fprintf(h, "scan-v1/%d/", size)
	fi, err := disk.OpenImageInfo(r)
	if err != nil {
		return "", err
	}
	if fi != nil && fi.Mode().IsRegular() {
		fmt.Fprintf(h, "%d/", fi.ModTime().UnixNano())
	}
	const sample int64 = 64 << 10
	buf := make([]byte, min(size, sample))
	last := size - int64(len(buf))
	prev := int64(-1)
	for _, offset := range []int64{0, (last / 2) / 4096 * 4096, last} {
		if offset == prev {
			continue
		}
		n, err := r.ReadAt(buf, offset)
		if n != len(buf) || err != nil {
			return "", fmt.Errorf("无法核对扫描源 @%d (%d/%d): %v", offset, n, len(buf), err)
		}
		_, _ = h.Write(buf)
		prev = offset
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func verifySource(snap *session.Snapshot) (disk.DiskReader, error) {
	if snap == nil || snap.SourceFingerprint == "" {
		return nil, fmt.Errorf("缺少原始数据源指纹，无法安全复用旧扫描，请重新扫描")
	}
	r, err := openSessionSource(snap.DrivePath)
	if err != nil {
		return nil, err
	}
	return verifyOpenedSource(r, snap.SourceFingerprint)
}

func verifyOpenedSource(r disk.DiskReader, expected string) (disk.DiskReader, error) {
	fp, err := fingerprint(r)
	if err != nil || fp != expected {
		_ = r.Close()
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("源盘或镜像已发生变化，已保留原会话，请重新连接原始数据源")
	}
	return r, nil
}

// Revalidate the very handle used to serve bytes, including for live scans.
// Reopening through the original reader preserves decryption and RAID layout.
type verifiedSource struct {
	disk.DiskReader
	fingerprint string
	image       os.FileInfo
}

func (r *verifiedSource) Reopen() (disk.DiskReader, error) {
	fresh, err := disk.OpenFresh(r.DiskReader)
	if err != nil {
		return nil, err
	}
	if r.image != nil {
		info, statErr := disk.OpenImageInfo(fresh)
		if statErr != nil || info == nil || !os.SameFile(r.image, info) {
			_ = fresh.Close()
			return nil, fmt.Errorf("镜像文件已被替换，请重新扫描")
		}
	}
	return verifyOpenedSource(disk.NewTimeoutReader(fresh, 0), r.fingerprint)
}

func (r *verifiedSource) SourcePaths() []string {
	return disk.SourcePaths(r.DiskReader)
}

func (r *verifiedSource) Cancel() error {
	if c, ok := r.DiskReader.(disk.Canceller); ok {
		return c.Cancel()
	}
	return nil
}

// PrepareResume verifies the saved source before the app clears its current view.
// Records outside the durable prefix are rediscovered by Scan.
func PrepareResume(snap *session.Snapshot, cb ScanCallbacks) (ScanCallbacks, error) {
	r, err := verifySource(snap)
	if err != nil {
		return cb, err
	}
	defer r.Close()
	size, err := r.Size()
	if err != nil {
		return cb, err
	}
	if err := validateCarvedRanges(snap.Files, size); err != nil {
		return cb, err
	}
	if snap.CarverResumeOffset < 0 || snap.CarverResumeOffset > size {
		return cb, fmt.Errorf("会话断点超出扫描源范围")
	}
	expected, onIdentity := snap.SourceFingerprint, cb.OnSourceFingerprint
	cb.OnSourceFingerprint = func(fp string, err error) error {
		if err != nil {
			return err
		}
		if fp != expected {
			return fmt.Errorf("续扫源与已保存会话不符")
		}
		if onIdentity != nil {
			return onIdentity(fp, nil)
		}
		return nil
	}
	if snap.Mode == string(types.ScanQuick) {
		return cb, nil
	}
	cb.resumeOffset = snap.CarverResumeOffset
	for _, f := range uniqueFiles(snap.Files) {
		if f.Source == "carver" && f.Offset >= 0 && f.Offset < cb.resumeOffset {
			copyFile := *f
			cb.resumeFiles = append(cb.resumeFiles, &copyFile)
		}
	}
	return cb, nil
}

func validateCarvedRanges(files []*types.RecoveredFile, size int64) error {
	for _, f := range files {
		if f != nil && f.Source == "carver" && (f.Offset < 0 || f.Size <= 0 || f.Size > size-f.Offset) {
			return fmt.Errorf("扫描文件 %s 的范围超出数据源", f.ID)
		}
	}
	return nil
}

func uniqueFiles(files []*types.RecoveredFile) []*types.RecoveredFile {
	out := make([]*types.RecoveredFile, 0, len(files))
	ids := make(map[string]int, len(files))
	for _, f := range files {
		if f == nil || f.ID == "" {
			continue
		}
		if i, ok := ids[f.ID]; ok {
			out[i] = f
			continue
		}
		ids[f.ID] = len(out)
		out = append(out, f)
	}
	return out
}

// RestoreScan reconstructs the needed filesystem indexes from the original
// source. No resident user data or keys are persisted. A failed restore leaves
// the live engine and on-disk checkpoint untouched.
func (e *Engine) RestoreScan(snap *session.Snapshot) error {
	return e.restoreScan(context.Background(), snap, false)
}

// RestoreSelection rechecks user-reviewed metadata against the source.
// Ordinary legacy sessions can lack creation dates parsed by newer scanners.
func (e *Engine) RestoreSelection(ctx context.Context, snap *session.Snapshot) error {
	return e.restoreScan(ctx, snap, true)
}

func (e *Engine) restoreScan(ctx context.Context, snap *session.Snapshot, strict bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r, err := verifySource(snap)
	if err != nil {
		return err
	}
	defer r.Close()
	size, err := r.Size()
	if err != nil {
		return err
	}
	if err := validateCarvedRanges(snap.Files, size); err != nil {
		return err
	}
	files := uniqueFiles(snap.Files)
	if len(files) == 0 {
		return fmt.Errorf("会话中没有文件，请继续扫描")
	}
	next := NewEngine()
	next.reader = r
	if err := next.rebuildIndexes(ctx, files, snap.IncludeDeletedPartitions, strict); err != nil {
		return err
	}
	info, err := disk.OpenImageInfo(r)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.scanning || e.recovering || e.previewCount > 0 || e.closed {
		return fmt.Errorf("引擎不可用，或当前扫描、预览、恢复尚未完成")
	}
	e.resetSourcesLocked()
	e.reader = &verifiedSource{DiskReader: disk.NewReader(snap.DrivePath), fingerprint: snap.SourceFingerprint, image: info}
	e.results = files
	e.ntfsSources = next.ntfsSources
	e.exfatSources = next.exfatSources
	e.fatSources = next.fatSources
	e.extSources = next.extSources
	e.apfsSources = next.apfsSources
	e.hfsplusSources = next.hfsplusSources
	e.btrfsSources = next.btrfsSources
	return nil
}

func (e *Engine) rebuildIndexes(ctx context.Context, files []*types.RecoveredFile, brute, strict bool) error {
	needed := make(map[string]bool)
	for _, f := range files {
		switch f.Source {
		case "carver", "ntfs-usn-hint":
			continue
		case "ntfs", "exfat", "fat", "ext", "hfsplus", "apfs", "btrfs":
			needed[f.Source] = true
		default:
			return fmt.Errorf("%s 来源需要重新连接并扫描", f.Source)
		}
	}
	if len(needed) == 0 {
		return nil
	}
	progress := func(types.ScanProgress) {}
	seen := make(map[string]*types.RecoveredFile)
	for source := range needed {
		if err := ctx.Err(); err != nil {
			return err
		}
		var entries []*types.RecoveredFile
		var err error
		switch source {
		case "ntfs":
			entries, err = e.runNTFSScan(ctx, e.reader, 0, brute, progress, nil)
		case "fat":
			entries, err = e.runFATScan(ctx, e.reader, brute, progress, nil)
		case "exfat":
			entries, err = e.runEXFATScan(ctx, e.reader, brute, progress, nil)
		case "ext":
			entries, err = e.runEXTScan(ctx, e.reader, brute, progress, nil)
		case "apfs":
			entries, err = e.runAPFSScan(ctx, e.reader, brute, progress, nil)
		case "hfsplus":
			entries, err = e.runHFSPlusScan(ctx, e.reader, brute, progress, nil)
		case "btrfs":
			entries, err = e.runBtrfsScan(ctx, e.reader, brute, progress, nil)
		}
		if err != nil {
			return fmt.Errorf("重建 %s 文件索引失败: %w", source, err)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		for _, f := range entries {
			seen[f.ID] = f
		}
	}
	for _, f := range files {
		if !needed[f.Source] {
			continue
		}
		found := seen[f.ID]
		if found == nil || found.Source != f.Source || found.FileName != f.FileName || found.Size != f.Size || found.Offset != f.Offset {
			return fmt.Errorf("无法核实 %s 文件的原始位置，请重新扫描", f.FileName)
		}
		if strict && (found.IsDeleted != f.IsDeleted || found.Extension != f.Extension || found.OriginalPath != f.OriginalPath ||
			f.CreatedTime != nil && (found.CreatedTime == nil || !found.CreatedTime.Equal(*f.CreatedTime))) {
			return fmt.Errorf("文件 %s 的删除状态、路径或创建信息已变化，请重新扫描", f.FileName)
		}
	}
	return nil
}
