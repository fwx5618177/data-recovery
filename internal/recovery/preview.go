package recovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/types"
)

var errPreviewComplete = errors.New("预览缓冲区已满")

type previewSink struct {
	buf   bytes.Buffer
	limit int
}

func (p *previewSink) Write(b []byte) (int, error) {
	n, err := p.buf.Write(b[:min(len(b), p.limit-p.buf.Len())])
	if err == nil && p.buf.Len() == p.limit {
		return n, errPreviewComplete
	}
	return n, err
}

// openPreviewReader reopens the original logical source, then applies a
// timeout without any scan-time zero-filling fallback.
func openPreviewReader(source disk.DiskReader) (disk.DiskReader, error) {
	fresh, err := disk.OpenFresh(source)
	if err != nil {
		return nil, fmt.Errorf("打开源盘失败: %w", err)
	}
	return disk.NewTimeoutReader(fresh, 3*time.Second), nil
}

// ReadFilePreview uses the same source mapping as recovery. Stop the stream
// once the requested bytes are available, without creating a temporary file.
func (e *Engine) ReadFilePreview(id string, limit int) ([]byte, error) {
	if limit <= 0 {
		limit = 1 << 20
	}
	return e.readPreview(id, min(limit, 8<<20))
}

func (e *Engine) readPreview(id string, limit int) ([]byte, error) {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, fmt.Errorf("引擎已关闭")
	}
	var file *types.RecoveredFile
	for _, f := range e.results {
		if f != nil && f.ID == id {
			copyFile := *f
			file = &copyFile
			break
		}
	}
	if file == nil {
		e.mu.Unlock()
		return nil, fmt.Errorf("未找到文件 ID=%s", id)
	}
	// Even a resident NTFS preview belongs to this scan source. Let the same
	// checked reader and bounded recovery writer serve all disk previews.
	e.previewCount++
	e.activeReads.Add(1)
	source := e.reader
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		e.previewCount--
		e.mu.Unlock()
		e.activeReads.Done()
	}()
	var reader disk.DiskReader
	if !isFileSource(file.Source) {
		if source == nil {
			return nil, fmt.Errorf("缺少 %s 预览源", file.Source)
		}
		var err error
		reader, err = openPreviewReader(source)
		if err != nil {
			return nil, err
		}
		defer reader.Close()
	}
	sink := &previewSink{limit: limit}
	w := &SafeWriter{ctx: context.Background(), reader: reader, preview: sink, bufSize: min(limit, 256<<10), sigDB: e.sigDB}
	defer w.closeArchive()
	err := e.writeSource(w, file, "")
	if err != nil && !errors.Is(err, errPreviewComplete) {
		return nil, err
	}
	return sink.buf.Bytes(), nil
}

func isFileSource(source string) bool {
	switch source {
	case "smb", "nfs", "android", "ios", "adb-pull", "local-copy":
		return true
	}
	return false
}

func (e *Engine) writeSource(w *SafeWriter, f *types.RecoveredFile, path string) error {
	switch f.Source {
	case "ntfs":
		return e.recoverNTFSFile(w, f, path)
	case "exfat":
		return e.recoverEXFATFile(w, f, path)
	case "fat":
		return e.recoverFATFile(w, f, path)
	case "ext":
		return e.recoverEXTFile(w, f, path)
	case "apfs":
		return e.recoverAPFSFile(w, f, path)
	case "hfsplus":
		return e.recoverHFSPlusFile(w, f, path)
	case "btrfs":
		return e.recoverBtrfsFile(w, f, path)
	case "carver":
		if w.preview != nil {
			if f.Size <= 0 {
				return fmt.Errorf("文件大小无效")
			}
			return streamRange(w.preview, w.reader, f.Offset, f.Size, false, make([]byte, min(int64(w.bufSize), f.Size)))
		}
		return w.WriteFile(f, path)
	}
	if !isFileSource(f.Source) {
		return fmt.Errorf("来源 %q 无可用文件数据", f.Source)
	}
	expected := f.Size
	if f.Source == "ios" && expected == 0 {
		expected = -1
	} // Manifest may omit Size.
	return w.output(f, path, expected, func(out io.Writer) error {
		switch f.Source {
		case "smb", "nfs":
			return e.streamNASFile(w.ctx, f, out)
		case "ios":
			return e.streamIOSFile(f, out)
		case "android":
			return e.streamAndroidFile(w, f, out)
		default:
			e.mu.RLock()
			dir := e.localSourceDir
			identity := e.localFiles[f.ID]
			e.mu.RUnlock()
			rel, err := filepath.Rel(dir, f.OriginalPath)
			if err != nil || !filepath.IsLocal(rel) {
				return fmt.Errorf("本地源文件不在扫描目录内")
			}
			check := func(st os.FileInfo, err error) error {
				if err != nil {
					return err
				}
				if !st.Mode().IsRegular() || st.Size() != f.Size || identity != nil && (!os.SameFile(st, identity) || !st.ModTime().Equal(identity.ModTime())) {
					return fmt.Errorf("本地文件已替换或修改，请重新扫描")
				}
				return nil
			}
			if err := check(os.Lstat(f.OriginalPath)); err != nil {
				return err
			}
			src, err := os.OpenInRoot(dir, rel)
			if err != nil {
				return err
			}
			defer src.Close()
			if err := check(src.Stat()); err != nil {
				return err
			}
			_, err = io.Copy(out, src)
			if changed := check(src.Stat()); changed != nil {
				return changed
			}
			return err
		}
	})
}
