package recovery

import (
	"bytes"
	"errors"
	"strings"
	"time"

	"data-recovery/internal/imagefile"
	"data-recovery/internal/types"
)

// Bound both open descriptors and the amount of work pending at cancellation.
// The queue holds file metadata, never buffers from the source device.
const maxPendingPhotos = 8

type pendingPhoto struct {
	file    *types.RecoveredFile
	start   time.Time
	stage   *stagedOutput
	done    chan error
	syncErr error
	checked chan bool
}

func (b *recoveryBatch) queuePhoto(file *types.RecoveredFile, opts RecoverOptions) {
	start := time.Now()
	w := b.writer
	path, err := w.recoveryPath(file, opts)
	if err != nil {
		b.drain()
		if w.ctx.Err() == nil {
			b.record(file, RecoveryStateSkipped, "", "生成输出路径失败: "+err.Error(), start)
		}
		return
	}
	// Pending outputs have not yet reserved their public names.
	for _, p := range b.pending {
		if strings.EqualFold(p.stage.path, path) {
			b.drain()
			if w.ctx.Err() != nil {
				return
			}
			path = resolveConflict(path)
			break
		}
	}
	var raw []byte
	stage, err := w.stageOutput(w.root, path, file.Size, w.carvedStream(file, &raw))
	if err != nil {
		b.drain()
		if w.ctx.Err() == nil {
			b.completeFile(file, path, start, err)
		}
		return
	}
	done := make(chan error, 1)
	// Decoding and storage latency can overlap. Only use the result
	// after a successful re-read with the same SHA-256.
	var checked chan bool
	ext := photoExtension(file)
	kind := imagefile.Format(ext)
	if len(raw) > 0 && (kind == "png" || (kind == "jpeg" && bytes.HasSuffix(raw, []byte{255, 217}))) {
		checked = make(chan bool, 1)
		go func() {
			_, err := imagefile.Inspect(w.ctx, raw, ext)
			checked <- err == nil && fillCopy(w.ctx, raw, ext).data == nil
		}()
	}
	b.pending = append(b.pending, pendingPhoto{file: file, start: start, stage: stage, done: done, checked: checked})
	go func() { done <- syncStaged(stage) }()
}

func (b *recoveryBatch) finishFirst() {
	p := b.pending[0]
	b.pending = b.pending[1:]
	w := b.writer
	w.inferred = false
	err := w.publishOutput(p.stage, p.file, p.syncErr)
	if p.checked != nil {
		w.photoVerified = <-p.checked && err == nil
	}
	if err == nil || w.ctx.Err() == nil {
		b.completeFile(p.file, p.stage.path, p.start, err)
		b.progress(p.file.FileName)
	}
	w.photoVerified = false
	w.photoBytes = nil
}

func (b *recoveryBatch) drain() {
	if len(b.pending) == 0 || b.writer.ctx.Err() != nil {
		return
	}
	for i := range b.pending {
		b.pending[i].syncErr = <-b.pending[i].done
	}
	finishSync(b.pending)
	for i := range b.pending {
		p := &b.pending[i]
		p.syncErr = errors.Join(p.syncErr, p.stage.tmp.Close())
		p.done = nil
	}
	for len(b.pending) > 0 && b.writer.ctx.Err() == nil {
		b.finishFirst()
	}
}

func (b *recoveryBatch) discardPending() {
	for _, p := range b.pending {
		if p.done != nil {
			<-p.done
			_ = p.stage.tmp.Close()
		}
		if p.checked != nil {
			<-p.checked
		}
		_ = p.stage.root.Remove(p.stage.tmpName)
	}
	b.pending = nil
}
