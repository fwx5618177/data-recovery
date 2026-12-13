package ocr

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxLanguageBytes = 64 << 20

func languageCode(code string) bool {
	return len(code) >= 2 && len(code) <= 32 && strings.Trim(code, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") == "" && filepath.IsLocal(code+".traineddata")
}

func languageInstalled(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 1024 && info.Size() <= maxLanguageBytes
}

// Never truncate an existing cache file in place: it may be a symlink,
// a hard link, or a previously downloaded model still in use.
func storeCache(path string, src io.Reader, minBytes int64) error {
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return errors.New("OCR 缓存目标必须为普通文件")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tessdata-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(src, maxLanguageBytes+1))
	closed := f.Close()
	if err != nil {
		return err
	}
	if closed != nil {
		return closed
	}
	if n < minBytes || n > maxLanguageBytes {
		return fmt.Errorf("OCR 缓存内容大小异常 (%d 字节)", n)
	}
	return os.Rename(f.Name(), path)
}
