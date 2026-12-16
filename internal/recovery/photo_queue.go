package recovery

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"time"

	"data-recovery/internal/imagefile"
	"data-recovery/internal/types"
	"data-recovery/internal/validator"
)

// Bound both open descriptors and the amount of work pending at cancellation.
// Share one cache barrier across small outputs, without scaling the
// memory budget with the descriptor limit. Repairs add at most one file each.
const maxPendingPhotos = 32
const maxPendingBytes = 16 << 20

type pendingPhoto struct {
	file     *types.RecoveredFile
	start    time.Time
	stage    *stagedOutput
	done     chan error
	syncErr  error
	checked  chan bool
	tail     chan *pendingPhoto
	repaired *pendingPhoto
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
	p := pendingPhoto{file: file, start: start, stage: stage, done: done, checked: checked}
	if len(raw) > 0 && kind == "jpeg" && checked == nil {
		tail := make(chan *pendingPhoto, 1)
		p.tail = tail
		go func() { tail <- w.prepareTail(raw, path) }()
	}
	b.pending = append(b.pending, p)
	b.pendingBytes += file.Size
	go func() { done <- syncStaged(stage) }()
}

// A missing EOI is common on erased media. Stage a separate derived file
// only when every expected block is present and the exact end is known.
// This worker never publishes a name or mutates deduplication state.
func (w *SafeWriter) prepareTail(raw []byte, path string) *pendingPhoto {
	if validator.JPEGScanEnd(w.ctx, raw) != len(raw) {
		return nil
	}
	candidate := append(raw, 255, 217)
	if _, err := imagefile.Inspect(w.ctx, candidate, "jpg"); err != nil {
		return nil
	}
	dst := imageCopyPath(path, "end-marker", "jpg")
	s, err := w.stageOutput(w.root, dst, int64(len(candidate)), func(out io.Writer) error {
		_, err := out.Write(candidate)
		return err
	})
	if err != nil {
		return nil
	}
	return &pendingPhoto{stage: s, syncErr: syncStaged(s)}
}

func (b *recoveryBatch) finishFirst() {
	p := b.pending[0]
	b.pending = b.pending[1:]
	w := b.writer
	w.inferred = false
	if p.repaired != nil {
		defer func() {
			if w.preparedTail != nil {
				_ = p.repaired.stage.root.Remove(p.repaired.stage.tmpName)
			}
			w.preparedTail = nil
		}()
		w.preparedTail = p.repaired
	}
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
	b.pendingBytes = 0
	var stages []*pendingPhoto
	for i := range b.pending {
		p := &b.pending[i]
		p.syncErr = <-p.done
		p.done = nil
		stages = append(stages, p)
		if p.tail != nil {
			p.repaired = <-p.tail
			p.tail = nil
			if p.repaired != nil {
				stages = append(stages, p.repaired)
			}
		}
	}
	finishSync(stages)
	for _, p := range stages {
		p.syncErr = errors.Join(p.syncErr, p.stage.tmp.Close())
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
		if p.tail != nil {
			p.repaired = <-p.tail
			if p.repaired != nil {
				_ = p.repaired.stage.tmp.Close()
			}
		}
		if p.repaired != nil {
			_ = p.repaired.stage.root.Remove(p.repaired.stage.tmpName)
		}
		if p.checked != nil {
			<-p.checked
		}
		_ = p.stage.root.Remove(p.stage.tmpName)
	}
	b.pending = nil
}
