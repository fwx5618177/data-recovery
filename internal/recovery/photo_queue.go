package recovery

import (
	"strings"
	"time"

	"data-recovery/internal/types"
)

// Bound both open descriptors and the amount of work pending at cancellation.
// The queue holds file metadata, never buffers from the source device.
const maxPendingPhotos = 8

type pendingPhoto struct {
	file  *types.RecoveredFile
	start time.Time
	stage *stagedOutput
	done  chan error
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
	stage, err := w.stageOutput(w.root, path, file.Size, w.carvedStream(file))
	if err != nil {
		b.drain()
		if w.ctx.Err() == nil {
			b.completeFile(file, path, start, err)
		}
		return
	}
	done := make(chan error, 1)
	b.pending = append(b.pending, pendingPhoto{file, start, stage, done})
	go func() { done <- stage.syncClose() }()
}

func (b *recoveryBatch) finishFirst() {
	p := b.pending[0]
	b.pending = b.pending[1:]
	w := b.writer
	w.inferred = false
	err := w.publishOutput(p.stage, p.file, <-p.done)
	if err == nil || w.ctx.Err() == nil {
		b.completeFile(p.file, p.stage.path, p.start, err)
		b.progress(p.file.FileName)
	}
	w.photoBytes = nil
}

func (b *recoveryBatch) drain() {
	for len(b.pending) > 0 && b.writer.ctx.Err() == nil {
		b.finishFirst()
	}
}

func (b *recoveryBatch) discardPending() {
	for _, p := range b.pending {
		<-p.done
		_ = p.stage.root.Remove(p.stage.tmpName)
	}
	b.pending = nil
}
