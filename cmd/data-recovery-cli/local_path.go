package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/storageplan"
)

func createLocalDestination(dir, binding string) error {
	root, err := storageplan.CreateDestination(dir, binding)
	if err != nil {
		return err
	}
	return root.Close()
}

// Inspect exactly one local entry under its parent, without following
// a final link or accepting a path derived from an untrusted report.
func localEntry(path string) (os.FileInfo, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	name := filepath.Base(path)
	if filepath.Dir(path) == path {
		name = "."
	}
	return parent.Lstat(name)
}

func checkLocalDirectory(path string) error {
	dir, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := localEntry(dir)
	if err != nil || !info.IsDir() {
		return errors.New("需要普通目录")
	}
	return nil
}

func validateLocalDestination(src, out string) error {
	if !disk.IsDevicePath(src) {
		file, err := filepath.Abs(src)
		if err != nil {
			return err
		}
		st, e := localEntry(file)
		if e != nil || !st.Mode().IsRegular() && st.Mode()&os.ModeDevice == 0 {
			return errors.New("请指定可用的源设备或镜像")
		}
	}
	if disk.IsDevicePath(out) || strings.TrimSpace(out) == "" {
		return errors.New("输出必须是普通目录")
	}
	dir, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	for {
		st, e := localEntry(dir)
		if e == nil {
			if !st.IsDir() {
				return errors.New("输出路径含有文件或链接")
			}
			break
		}
		if !os.IsNotExist(e) || filepath.Dir(dir) == dir {
			return e
		}
		dir = filepath.Dir(dir)
	}
	return disk.ValidateOutputPath(src, out)
}
