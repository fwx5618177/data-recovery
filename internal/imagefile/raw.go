package imagefile

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/image/tiff"
)

func rawFormat(ext string) bool {
	switch strings.TrimPrefix(strings.ToLower(ext), ".") {
	case "dng", "cr2", "cr3", "arw", "nef", "pef", "orf", "rw2", "raf", "raw":
		return true
	}
	return false
}

// Only use a system installation. The setting enables this integration,
// it cannot supply an executable or arguments.
func rawDecoder() string {
	switch runtime.GOOS {
	case "windows":
		return `C:\Program Files\LibRaw\bin\dcraw_emu.exe`
	case "darwin":
		if _, err := os.Stat("/opt/homebrew/bin/dcraw_emu"); err == nil {
			return "/opt/homebrew/bin/dcraw_emu"
		}
		return "/usr/local/bin/dcraw_emu"
	case "linux":
		return "/usr/bin/dcraw_emu"
	}
	return ""
}

// Never search PATH, run a delegate selected by the input, pass the source
// path to an external process, or default the work directory to a source disk.
// A clean process directory contains one private copy of the reviewed bytes.
func decodeRaw(ctx context.Context, raw []byte, ext string) (img image.Image, resultErr error) {
	containerErr := checkContainer(raw, ext)
	if !errors.Is(containerErr, ErrUnverified) || os.Getenv("DATA_RECOVERY_LIBRAW") != "1" {
		return nil, containerErr
	}
	base := os.Getenv("DATA_RECOVERY_RAW_TEMP")
	executable := rawDecoder()
	if executable == "" || !filepath.IsAbs(base) || checkPath(base) != nil {
		return nil, fmt.Errorf("%w：需要系统安装的 LibRaw 和独立工作目录", ErrUnverified)
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, fmt.Errorf("%w：无法打开 RAW 工作目录", ErrUnverified)
	}
	defer root.Close()
	sub := "dr-raw-" + rand.Text()
	if err = root.Mkdir(sub, 0700); err != nil {
		return nil, fmt.Errorf("%w：无法创建 RAW 临时目录", ErrUnverified)
	}
	dir := filepath.Join(base, sub)
	defer func() {
		if err := root.RemoveAll(sub); err != nil {
			img = nil
			resultErr = fmt.Errorf("%w：RAW 临时副本清理失败，请检查 %s", ErrUnverified, dir)
		}
	}()
	const file = "input.raw"
	f, err := root.OpenFile(filepath.Join(sub, file), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("%w：无法创建 RAW 副本", ErrUnverified)
	}
	_, err = f.Write(raw)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return nil, fmt.Errorf("%w：无法写入 RAW 副本", ErrUnverified)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Full resolution, RGB TIFF, output only to stdout. Require both an
	// error-free LibRaw run and an independent decode of the exported raster.
	cmd := exec.CommandContext(ctx, executable, "-T", "-Z", "-", "-q", "0", "-mem", file)
	cmd.Dir = dir
	cmd.WaitDelay = 2 * time.Second
	var out rawOutput
	out.limit = 3*MaxPhotoPixels + (1 << 20)
	var diagnostics rawOutput
	diagnostics.limit = 64 << 10
	cmd.Stdout = &out
	cmd.Stderr = &diagnostics
	if err := cmd.Run(); err != nil || diagnostics.buf.Len() != 0 || ctx.Err() != nil {
		return nil, fmt.Errorf("%w：LibRaw 未能无警告解码该文件", ErrUnverified)
	}
	cfg, err := tiff.DecodeConfig(bytes.NewReader(out.buf.Bytes()))
	if err != nil || !ValidPhotoDimensions(cfg.Width, cfg.Height) {
		return nil, fmt.Errorf("%w：RAW 输出尺寸或格式无效", ErrUnverified)
	}
	img, err = tiff.Decode(bytes.NewReader(out.buf.Bytes()))
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return nil, fmt.Errorf("%w：RAW 输出不完整", ErrUnverified)
	}
	return img, ctx.Err()
}

type rawOutput struct {
	buf   bytes.Buffer
	limit int
}

func (w *rawOutput) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.buf.Len() {
		return 0, fmt.Errorf("RAW 输出超限")
	}
	return w.buf.Write(p)
}
