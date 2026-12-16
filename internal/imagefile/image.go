// Package imagefile bounds local image ingestion for OCR and duplicate search.
package imagefile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/safefile"
)

const (
	MaxBytes  = 32 << 20
	maxSide   = 12000
	MaxPixels = 32_000_000
)

var errUnsafe = errors.New("图片路径含链接、非常规文件或读取中已变化")

// Check every component before walking. macOS aliases /var and /tmp to
// /private/var and /private/tmp, including paths returned by os.TempDir.
func checkPath(name string) error {
	if name == "" || disk.IsDevicePath(name) || strings.HasPrefix(strings.ReplaceAll(name, `\`, "/"), "//") {
		return errUnsafe
	}
	abs, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	expected, err := safefile.ExpandLocalName(abs)
	if err != nil {
		return errUnsafe
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	if resolved != expected && !(runtime.GOOS == "windows" && strings.EqualFold(expected, resolved)) {
		return errUnsafe
	}
	return nil
}

// Walk never follows symlinks. Desktop searches can skip unreadable items.
// CLI searches must distinguish a real empty result from an incomplete walk.
func Walk(ctx context.Context, dir string, strict bool, visit func(path string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkPath(dir); err != nil {
		return err
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return errors.New("需要可读取的图片目录")
	}
	return filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && d.IsDir() {
			return nil
		}
		if err == nil && d.Type()&os.ModeSymlink != 0 {
			err = errUnsafe
		}
		if err == nil {
			err = visit(path)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && (strict || path == dir) {
			return fmt.Errorf("处理图片路径 %q 失败: %w", path, err)
		}
		return nil
	})
}

// Snapshot through a no-follow, non-blocking handle. Consumers receive only
// these verified bytes; no decoder or subprocess reopens the original path.
func Read(ctx context.Context, path string) ([]byte, error) {
	return readSnapshot(ctx, path, MaxBytes)
}
func ReadPhoto(ctx context.Context, path string) ([]byte, error) {
	return readSnapshot(ctx, path, MaxPhotoBytes)
}
func readSnapshot(ctx context.Context, path string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkPath(path); err != nil {
		return nil, err
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() {
		return nil, errUnsafe
	}
	if before.Size() <= 0 || before.Size() > limit {
		return nil, fmt.Errorf("图片为空或超过 %d MiB", limit>>20)
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	same := func(info os.FileInfo) bool {
		return info != nil && info.Mode().IsRegular() && os.SameFile(before, info) && before.Size() == info.Size() && before.ModTime().Equal(info.ModTime())
	}
	if st, e := f.Stat(); e != nil || !same(st) {
		return nil, errUnsafe
	}
	raw := make([]byte, int(before.Size()))
	if _, err = io.ReadFull(contextReader{ctx, f}, raw); err != nil {
		return nil, err
	}
	if st, e := os.Lstat(path); e != nil || !same(st) {
		return nil, errUnsafe
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return raw, nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b[:min(len(b), 64<<10)])
}

func ValidDimensions(width, height int) bool {
	return width > 0 && height > 0 && width <= maxSide && height <= maxSide && width*height <= MaxPixels
}

func Decode(ctx context.Context, raw []byte) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(raw) > MaxBytes {
		return nil, errors.New("图片超过 32 MiB")
	}
	cfg, format, e := image.DecodeConfig(contextReader{ctx, bytes.NewReader(raw)})
	if e != nil || !ValidDimensions(cfg.Width, cfg.Height) || (format != "gif" && format != "png" && format != "jpeg") {
		return nil, errors.New("图片格式、文件头或尺寸无效，单边限 12000 像素，合计限 3200 万像素")
	}
	img, kind, err := image.Decode(contextReader{ctx, bytes.NewReader(raw)})
	if err != nil {
		return nil, err
	}
	if kind != format || !ValidDimensions(img.Bounds().Dx(), img.Bounds().Dy()) {
		return nil, errors.New("图片解码尺寸无效")
	}
	return img, ctx.Err()
}
