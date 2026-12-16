package recovery

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/types"
	"data-recovery/internal/validator"
)

// RecoverOptions 恢复选项，暴露给前端细粒度控制的开关。
type RecoverOptions struct {
	// AllowSameDisk=true 时跳过"恢复目录与源盘同一物理磁盘"的安全检查。
	// 业界标准实践是拒绝同盘恢复（可能覆盖源扇区）。仅在用户显式勾选"我已了解风险"时才启用。
	AllowSameDisk bool
	// ArchiveByExifDate=true 时图片按 EXIF 拍摄日期分子目录（YYYY/MM/）。
	// 用户找回 5 万张照片后最大需求是分类。
	ArchiveByExifDate bool
}

// Recover 恢复选中的文件到输出目录
//
// 参数:
//   - fileIDs:    要恢复的文件 ID 列表
//   - outputDir:  输出目录路径
//   - callbacks:  恢复回调函数集合
func (e *Engine) Recover(
	fileIDs []string,
	outputDir string,
	callbacks RecoverCallbacks,
) (*RecoveryResult, error) {
	return e.RecoverWithOptions(fileIDs, outputDir, RecoverOptions{}, callbacks)
}

// RecoverWithOptions 是 Recover 的扩展版本，接受 RecoverOptions。
// 保留 Recover 兼容老调用点；新调用点优先走这个。
func (e *Engine) RecoverWithOptions(
	fileIDs []string,
	outputDir string,
	opts RecoverOptions,
	callbacks RecoverCallbacks,
) (*RecoveryResult, error) {
	return e.recoverWithRoot(context.Background(), fileIDs, outputDir, nil, opts, callbacks)
}

// RecoverInto uses the caller's already opened directory for every write,
// including the recovery manifest. It never permits a same-disk override.
func (e *Engine) RecoverInto(ctx context.Context, fileIDs []string, root *os.Root) (*RecoveryResult, error) {
	if root == nil || !filepath.IsAbs(root.Name()) {
		return nil, errors.New("缺少已确认的恢复目录")
	}
	return e.recoverWithRoot(ctx, fileIDs, root.Name(), root, RecoverOptions{}, RecoverCallbacks{})
}

func (e *Engine) recoverWithRoot(parent context.Context, fileIDs []string, outputDir string, root *os.Root, opts RecoverOptions, callbacks RecoverCallbacks) (result *RecoveryResult, err error) {
	if err = parent.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	if e.closed || e.recovering {
		e.mu.Unlock()
		return nil, fmt.Errorf("引擎已关闭或已有恢复任务正在进行中")
	}
	ctx, cancel := context.WithCancel(parent)
	e.recoverCancel = cancel
	e.recovering = true
	e.lastRecovery = nil
	e.activeReads.Add(1)
	reader := e.reader
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		if ctx.Err() != nil {
			result = nil
			err = fmt.Errorf("恢复操作已取消: %w", ctx.Err())
		}
		e.recovering = false
		e.recoverCancel = nil
		e.mu.Unlock()
		cancel()
		e.activeReads.Done()
	}()

	if err := e.validateTarget(outputDir, opts.AllowSameDisk); err != nil {
		return nil, err
	}

	targetFiles, missing := e.recoveryTargets(fileIDs)
	if len(targetFiles) == 0 {
		return nil, fmt.Errorf("未找到要恢复的文件 (请求 %d 个 ID)", len(fileIDs))
	}
	var recoverReader disk.DiskReader
	if reader != nil {
		recoverReader, err = disk.OpenFresh(reader)
		if err != nil {
			return nil, fmt.Errorf("打开恢复源磁盘失败: %w", err)
		}
		defer recoverReader.Close()
	} else {
		for _, f := range targetFiles {
			if !isFileSource(f.Source) {
				return nil, fmt.Errorf("缺少 %s 恢复源", f.Source)
			}
		}
	}
	if root == nil {
		if err := os.MkdirAll(outputDir, 0755); err != nil {
			return nil, fmt.Errorf("创建恢复目录失败: %w", err)
		}
		root, err = os.OpenRoot(outputDir)
		if err != nil {
			return nil, fmt.Errorf("打开恢复目录失败: %w", err)
		}
		defer root.Close()
	}
	writer := NewSafeWriter(recoverReader, outputDir)
	writer.root = root
	writer.ctx = ctx
	defer writer.closeArchive()

	writer.seenHashes = make(map[string]string)
	batch := &recoveryBatch{
		writer:    writer,
		validator: validator.NewValidator(recoverReader),
		callbacks: callbacks,
		result:    &RecoveryResult{Total: len(targetFiles) + len(missing)},
	}
	batch.progress("")
	defer batch.discardPending()
	// Preserve source order for sequential access (including Android tar streams).
	for _, file := range targetFiles {
		if ctx.Err() != nil {
			break
		}
		queued := file.Source == "carver" && isPhoto(file) && file.Size > 0 && file.Size <= int64(writer.bufSize)
		if !queued || len(batch.pending) >= maxPendingPhotos || batch.pendingBytes+file.Size > maxPendingBytes {
			batch.drain()
		}
		if ctx.Err() != nil {
			break
		}
		batch.progress(file.FileName)
		if ctx.Err() != nil {
			break
		}
		if queued {
			batch.queuePhoto(file, opts)
		} else {
			e.recoverOne(batch, file, opts)
			batch.progress(file.FileName)
		}
	}
	batch.drain()
	for _, id := range missing {
		if ctx.Err() != nil {
			break
		}
		batch.record(&types.RecoveredFile{ID: id}, RecoveryStateFailed, "", "扫描结果中未找到此 ID", time.Now())
		batch.progress("")
	}
	e.mu.Lock()
	e.lastRecovery = batch.result.Records
	e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	batch.progress("")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	manifest, digest, err := exportManifest(batch.result.Records, targetFiles, root)
	if err != nil {
		return batch.result, fmt.Errorf("恢复清单未能保存: %w", err)
	}
	batch.result.ManifestPath = manifest
	batch.result.ManifestSHA256 = digest
	return batch.result, nil
}

// Work on private copies so validation, repair and hashing never race with a
// preview, the event stream, or a live scan. Duplicate requested IDs count once.
func (e *Engine) recoveryTargets(fileIDs []string) ([]*types.RecoveredFile, []string) {
	e.mu.RLock()
	idSet := make(map[string]bool, len(fileIDs))
	for _, id := range fileIDs {
		idSet[id] = true
	}

	var targetFiles []*types.RecoveredFile
	for _, f := range e.results {
		if f != nil && idSet[f.ID] {
			copyFile := *f
			copyFile.SHA256 = ""
			targetFiles = append(targetFiles, &copyFile)
			delete(idSet, f.ID)
		}
	}
	e.mu.RUnlock()

	var missing []string
	for _, id := range fileIDs {
		if idSet[id] {
			missing = append(missing, id)
			delete(idSet, id)
		}
	}
	sort.SliceStable(targetFiles, func(i, j int) bool {
		return ntfsFirstLess(targetFiles[i].Source, targetFiles[j].Source)
	})
	return targetFiles, missing
}

// Duplicate records remain "skipped" on the wire and have a separate counter.
const duplicateFile FileRecoveryState = "duplicate"

type recoveryBatch struct {
	pending      []pendingPhoto
	pendingBytes int64
	writer       *SafeWriter
	validator    *validator.Validator
	callbacks    RecoverCallbacks
	result       *RecoveryResult
	written      int64
}

func (b *recoveryBatch) progress(name string) {
	if b.callbacks.OnProgress == nil {
		return
	}
	r := b.result
	b.callbacks.OnProgress(types.RecoveryProgress{Current: len(r.Records), Total: r.Total, CurrentFile: name,
		BytesWritten: b.written, Success: r.Succeeded, Partial: r.Partial, Failed: r.Failed})
}

func (b *recoveryBatch) record(f *types.RecoveredFile, state FileRecoveryState, path, msg string, start time.Time) {
	r := b.result
	switch state {
	case RecoveryStateSuccess:
		r.Succeeded++
		b.written += f.Size
		if strings.Contains(path, "_low_confidence") {
			r.LowConfidence++
		}
	case RecoveryStatePartial:
		r.Partial++
	case RecoveryStateFailed:
		r.Failed++
	case RecoveryStateSkipped:
		r.Skipped++
	case duplicateFile:
		state = RecoveryStateSkipped
		r.Duplicates++
	}
	r.Records = append(r.Records, &FileRecoveryRecord{
		FileID: f.ID, FileName: f.FileName, Category: string(f.Category), Size: f.Size, SizeHuman: types.FormatSize(f.Size),
		State: state, OutputPath: path, SHA256: f.SHA256, Message: msg, DurationMs: time.Since(start).Milliseconds(), CompletedAt: time.Now(),
	})
}

func (e *Engine) recoverOne(b *recoveryBatch, file *types.RecoveredFile, opts RecoverOptions) {
	started := time.Now()
	w := b.writer
	w.inferred = false
	w.photoBytes = nil
	defer func() { w.photoBytes = nil }()
	photo := isPhoto(file)
	if file.Source == "carver" && !photo {
		verify := b.validator.ValidateDeep(file)
		if !verify.IsValid {
			b.record(file, RecoveryStateSkipped, "", "校验失败: "+verify.Message, started)
			return
		}
	}
	path, err := w.recoveryPath(file, opts)
	if err != nil {
		b.record(file, RecoveryStateSkipped, "", "生成输出路径失败: "+err.Error(), started)
		return
	}
	err = e.writeSource(w, file, path)
	b.completeFile(file, path, started, err)
}

func (w *SafeWriter) recoveryPath(file *types.RecoveredFile, opts RecoverOptions) (string, error) {
	dir := w.outputDir
	if opts.ArchiveByExifDate && file.Category == types.CategoryImage {
		if sub := exifArchiveSubdir(w.reader, file); sub != "" {
			dir = filepath.Join(dir, sub)
		}
	}
	return w.GenerateOutputPath(file, dir)
}

func (b *recoveryBatch) completeFile(file *types.RecoveredFile, path string, started time.Time, err error) {
	w := b.writer
	if err != nil {
		var partial *PartialWriteError
		msg := err.Error()
		if errors.As(err, &partial) {
			msg = "部分恢复已清理: " + msg
		}
		b.record(file, RecoveryStateFailed, "", msg, started)
		return
	}

	// Only a carved duplicate is discarded. Preserve distinct original paths.
	if prev, dup := w.seenHashes[file.SHA256]; dup && file.Source == "carver" {
		msg := fmt.Sprintf("与已恢复文件内容重复 (SHA256=%.12s...)，已去重：保留 %s", file.SHA256, prev)
		b.record(file, duplicateFile, "", msg, started)
		return
	}
	w.seenHashes[file.SHA256] = path
	state, msg := RecoveryStateSuccess, ""
	var result *ImageResult
	if isPhoto(file) {
		im, copyErr := w.inspectPhoto(file, w.photoBytes, path)
		if copyErr != nil {
			im.Detail += "；" + copyErr.Error()
		}
		result = &im
		file.IsValid = im.Status == "decoded"
		file.ValidationMsg = im.Detail
		if !file.IsValid {
			file.Confidence = 0
			state, msg = RecoveryStatePartial, im.Detail
		}
		b.written += im.CopyBytes
	}
	if w.inferred {
		state = RecoveryStatePartial
		msg = strings.TrimSpace("已删除文件的 FAT 链已释放，仅按连续空闲簇提取候选。 " + msg)
		file.Confidence = 0
		file.IsValid = false
		file.ValidationMsg = msg
	}
	if state == RecoveryStatePartial {
		b.written += file.Size
	}
	b.record(file, state, path, msg, started)
	b.result.Records[len(b.result.Records)-1].Image = result
}
