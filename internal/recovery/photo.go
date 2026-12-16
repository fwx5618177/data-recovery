package recovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/imagefile"
	"data-recovery/internal/types"
	"data-recovery/internal/validator"
)

// ImageResult describes the original. Any derived image has its own path
// and digest. The original is always retained, even after a successful repair.
type ImageResult struct {
	Status     string `json:"status"`
	Detail     string `json:"detail"`
	Method     string `json:"method,omitempty"`
	CopyPath   string `json:"copyPath,omitempty"`
	CopySHA256 string `json:"copySha256,omitempty"`
	CopyBytes  int64  `json:"copyBytes,omitempty"`
}

func photoExtension(f *types.RecoveredFile) string {
	ext := f.Extension
	if ext == "" {
		ext = filepath.Ext(f.FileName)
	}
	return strings.ToLower(strings.TrimPrefix(ext, "."))
}

func isPhoto(f *types.RecoveredFile) bool {
	ext := photoExtension(f)
	return f.Category == types.CategoryImage || categorizeByExtension(ext) == types.CategoryImage || imagefile.Format(ext) != ""
}

type imageCopy struct {
	data              []byte
	ext, method, note string
}

func canStitch(raw []byte, ext string) bool {
	switch imagefile.Format(ext) {
	case "jpeg":
		return bytes.Contains(raw, []byte{255, 221, 0, 4})
	case "png":
		return bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n"))
	}
	return false
}

func fillCopy(ctx context.Context, raw []byte, ext string) imageCopy {
	if imagefile.Format(ext) == "jpeg" {
		if b := validator.CompactJPEG(ctx, raw); b != nil {
			return imageCopy{b, "jpg", "jpeg-fill", "按压缩单元核对并跳过连续填充区，已另存候选，请核对画面"}
		}
	}
	return imageCopy{}
}

func imageCandidate(ctx context.Context, raw []byte, ext string) imageCopy {
	if c := fillCopy(ctx, raw, ext); c.data != nil {
		return c
	}
	if canStitch(raw, ext) {
		if c := stitchImage(ctx, bytes.NewReader(raw), 0, int64(len(raw)), ext); c.data != nil {
			return c
		}
	}
	if imagefile.Format(ext) == "jpeg" {
		if r := validator.SalvageJPEG(raw); r.Repaired && r.Strategy != "original" {
			return imageCopy{r.RepairedBytes, "jpg", r.Strategy, r.HumanReadable}
		}
	}
	return imageCopy{}
}

func imageCopyPath(path, method, ext string) string {
	return resolveConflict(filepath.Join(filepath.Dir(path), sanitizeFilename(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))+"."+method+"."+ext))
}

func (w *SafeWriter) inspectPhoto(f *types.RecoveredFile, raw []byte, path string) (ImageResult, error) {
	ext := photoExtension(f)
	ctx := w.ctx
	if f.Size > imagefile.MaxPhotoBytes {
		return ImageResult{Status: "unverified", Detail: "原始数据已保留，文件超过 64 MiB 解码上限"}, nil
	}
	if w.photoVerified {
		return ImageResult{Status: "decoded", Detail: "图片已完整解码，原始字节已保留"}, nil
	}
	// publishOutput has already re-read and matched the source digest.
	if p := w.preparedTail; p != nil {
		dst := p.stage.path
		if p.syncErr == nil && dst == imageCopyPath(path, "end-marker", "jpg") {
			copyFile := &types.RecoveredFile{Source: "local-copy"}
			w.preparedTail = nil // publishOutput takes ownership of the temporary file.
			if err := w.publishOutput(p.stage, copyFile, nil); err != nil {
				return ImageResult{Status: "damaged", Detail: "缺少 JPEG 结束标记"}, err
			}
			return ImageResult{Status: "repaired", Detail: "已补充 JPEG 结束标记", Method: "end-marker", CopyPath: dst, CopySHA256: copyFile.SHA256, CopyBytes: p.stage.expected}, nil
		}
	}
	c := fillCopy(ctx, raw, ext)
	_, err := imagefile.Inspect(ctx, raw, ext)
	if c.data != nil {
		err = errors.New("JPEG 包含经压缩块验证的异常间隙")
	}
	if err == nil {
		return ImageResult{Status: "decoded", Detail: "图片已完整解码，原始字节已保留"}, nil
	}
	r := ImageResult{Status: "damaged", Detail: err.Error()}
	if errors.Is(err, imagefile.ErrUnverified) {
		r.Status = "unverified"
	}
	if ctx.Err() != nil {
		return r, nil
	}
	if r.Status == "damaged" && c.data == nil {
		if f.Source == "carver" && w.reader != nil && canStitch(raw, ext) {
			if size, e := w.reader.Size(); e == nil && size > f.Offset {
				c = stitchImage(ctx, w.reader, f.Offset, size-f.Offset, ext)
			}
		}
		if c.data == nil {
			c = imageCandidate(ctx, raw, ext)
		}
	}
	if c.data == nil {
		if thumb := imagefile.ExifThumbnail(raw); thumb != nil {
			c = imageCopy{thumb, "jpg", "exif-thumbnail", "仅救出内嵌缩略图，原图未验证成功"}
		}
	}
	if c.data == nil || ctx.Err() != nil {
		return r, nil
	}
	if _, err := imagefile.Inspect(ctx, c.data, c.ext); err != nil {
		return r, nil
	}
	// Use the same exclusive, rehashed publication as the original.
	dst := imageCopyPath(path, c.method, c.ext)
	copyFile := &types.RecoveredFile{Source: "local-copy"}
	if err := w.writeBytes(copyFile, dst, c.data, int64(len(c.data))); err != nil {
		return r, fmt.Errorf("副本写入失败: %w", err)
	}
	r.Status = "repaired"
	if c.method == "exif-thumbnail" {
		r.Status = "thumbnail"
	}
	r.Detail = c.note
	r.Method = c.method
	r.CopyPath, r.CopySHA256, r.CopyBytes = dst, copyFile.SHA256, int64(len(c.data))
	return r, nil
}

// RepairImage handles an already exported local file. It cannot access a
// device or overwrite an existing file. The caller selects an existing folder.
func RepairImage(ctx context.Context, path, dir string) (ImageResult, error) {
	raw, err := imagefile.ReadPhoto(ctx, path)
	if err != nil {
		return ImageResult{}, err
	}
	return RepairImageSnapshot(ctx, raw, filepath.Base(path), dir)
}

// RepairImageSnapshot operates only on the supplied, approved file contents.
func RepairImageSnapshot(ctx context.Context, raw []byte, name, dir string) (ImageResult, error) {
	path := filepath.Base(name)
	if dir == "" {
		return ImageResult{}, errors.New("请选择副本输出目录")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return ImageResult{}, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ImageResult{}, err
	}
	defer root.Close()
	w := NewSafeWriter(nil, dir)
	w.root, w.ctx = root, ctx
	f := &types.RecoveredFile{Source: "local-copy", Extension: strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), "."), Size: int64(len(raw))}
	r, err := w.inspectPhoto(f, raw, filepath.Join(dir, filepath.Base(path)))
	if ctx.Err() != nil {
		return r, ctx.Err()
	}
	return r, err
}

type ImagePreview struct {
	JPEG     []byte `json:"jpeg"`
	Embedded bool   `json:"embedded"`
	Method   string `json:"method,omitempty"`
}

func (e *Engine) PreviewImage(id string) (ImagePreview, error) {
	// Keep only one expensive preview alive per engine, including the read.
	e.imagePreview.Lock()
	defer e.imagePreview.Unlock()
	var ext string
	var size int64
	e.mu.RLock()
	for _, f := range e.results {
		if f != nil && f.ID == id {
			ext, size = photoExtension(f), f.Size
			break
		}
	}
	e.mu.RUnlock()
	if size > imagefile.MaxPhotoBytes {
		raw, err := e.readPreview(id, 256<<10)
		if err != nil {
			return ImagePreview{}, err
		}
		thumb := imagefile.ExifThumbnail(raw)
		if thumb == nil {
			return ImagePreview{}, fmt.Errorf("%w：超过 64 MiB 且未找到内嵌缩略图，可导出原始数据", imagefile.ErrUnverified)
		}
		b, _, err := imagefile.Thumbnail(context.Background(), thumb, "jpg")
		return ImagePreview{JPEG: b, Embedded: true}, err
	}
	raw, err := e.readPreview(id, imagefile.MaxPhotoBytes)
	if err != nil {
		return ImagePreview{}, err
	}
	ctx := context.Background()
	if c := fillCopy(ctx, raw, ext); c.data != nil {
		b, _, err := imagefile.Thumbnail(ctx, c.data, c.ext)
		return ImagePreview{JPEG: b, Method: c.method}, err
	}
	b, embedded, err := imagefile.Thumbnail(ctx, raw, ext)
	if (err != nil && !errors.Is(err, imagefile.ErrUnverified)) || embedded {
		if c := imageCandidate(ctx, raw, ext); c.data != nil {
			if candidate, sub, decodeErr := imagefile.Thumbnail(ctx, c.data, c.ext); decodeErr == nil && !sub {
				return ImagePreview{JPEG: candidate, Method: c.method}, nil
			}
		}
	}
	return ImagePreview{JPEG: b, Embedded: embedded}, err
}
