package surface

import (
	"errors"
	"os"
	"path/filepath"
)

// Hold the directory open to prevent inode reuse. Detect replacement or a
// changed mount before publishing another update under its path.
type Directory struct {
	file *os.File
	info os.FileInfo
}

func WatchDirectory(path string) (*Directory, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.IsDir() {
		_ = f.Close()
		return nil, errors.New("无效的输出目录")
	}
	return &Directory{file: f, info: fi}, nil
}
func (d *Directory) Check() error {
	fi, err := os.Lstat(d.file.Name())
	if err != nil || !os.SameFile(d.info, fi) {
		return errors.New("输出目录已替换或挂载点发生变化")
	}
	return nil
}
func (d *Directory) Close() error { return d.file.Close() }

// ClaimDirectory creates or opens the lock for a batch or one of its inputs.
// A previously created lock is opened read-only. Closing it releases the claim,
// including when the OS terminates a process without running deferred cleanup.
func ClaimDirectory(dir string, create bool) (*os.File, error) {
	path := filepath.Join(dir, ".surface.lock")
	flags := os.O_RDONLY
	if create {
		flags = os.O_CREATE | os.O_EXCL | os.O_RDWR
	} else {
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, errors.New("缺少原始任务锁，请使用原目录中的断点")
		}
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		_ = f.Close()
		return nil, errors.New("该检测任务或续扫仍在运行，无法取得独占锁")
	}
	return f, nil
}
