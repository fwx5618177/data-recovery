package surfacebatch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"data-recovery/internal/disk"
)

// Authorization is a snapshot supplied by the MCP server through the private
// job pipe. It must never be reconstructed from client input or a saved plan.
type Authorization struct {
	Root    Grant
	Sources []Grant
}

type Grant struct {
	Path    string
	Stamp   imageStamp
	Offline bool
}

func GrantFile(path string, info os.FileInfo) (Grant, error) {
	id := imageIdentity(path, info)
	if id == "" {
		return Grant{}, errors.New("无法固定授权路径的文件身份")
	}
	return Grant{Path: path, Stamp: imageStamp{ID: id, Size: info.Size(), Modified: info.ModTime().UnixNano()}}, nil
}

// GrantOffline records only a canonical name. It cannot authorize a later open.
func GrantOffline(path string) (Grant, error) {
	p, err := filepath.Abs(path)
	if err != nil || path == "" {
		return Grant{}, errors.New("离线来源须为已移走的镜像原路径")
	}
	if _, err = os.Lstat(p); !os.IsNotExist(err) {
		return Grant{}, errors.New("仍存在或无法核实的文件不可作为离线项")
	}
	p = resolveParent(p)
	if disk.IsDevicePath(p) {
		return Grant{}, errors.New("离线项仅适用于镜像")
	}
	return Grant{Path: p, Offline: true}, nil
}

// Check the *opened* file on every pass, including the final fingerprint.
// A path check alone cannot detect a rename between stat and open.
func (g Grant) checkImage(f *os.File, info os.FileInfo) error {
	if g.Offline || g.Path != f.Name() || !info.Mode().IsRegular() || g.Stamp.ID == "" ||
		g.Stamp.Size != info.Size() || g.Stamp.Modified != info.ModTime().UnixNano() || g.Stamp.ID != openedIdentity(f, info) {
		return errors.New("打开的文件与授权镜像不符，未读取数据")
	}
	return nil
}

func (a *Authorization) checkSources(p *Request) error {
	if p.Offline || len(a.Sources) != len(p.Paths) {
		return errors.New("任务与授权来源不一致")
	}
	for i, g := range a.Sources {
		if g.Path != p.Paths[i] {
			return fmt.Errorf("第 %d 项授权路径已变化", i+1)
		}
		if disk.IsDevicePath(g.Path) {
			if g.Offline || !p.Opt.RequireSmart || p.serial(i) == "" {
				return errors.New("授权设备必须核对序列号和 SMART")
			}
			continue
		}
		if g.Offline {
			if _, err := os.Lstat(g.Path); !os.IsNotExist(err) || p.ResumeBatch == "" || p.resume.steps[i].Action != "reused" {
				return fmt.Errorf("第 %d 项离线来源仅可沿用已完成的检测记录", i+1)
			}
			continue
		}
		if p.resume != nil {
			switch p.resume.steps[i].Action {
			case "reused", "blocked":
				continue // no source will be opened
			}
		}
		planned := p.images[i]
		if g.Stamp.ID == "" || g.Stamp.ID != planned.ID || g.Stamp.Size != planned.Size ||
			g.Stamp.Modified != planned.Modified || !g.Stamp.matches(g.Path) {
			return fmt.Errorf("第 %d 项授权镜像不可用或已变化", i+1)
		}
	}
	return nil
}

// CheckRoot rejects redirected paths before loading any resume metadata.
func (a *Authorization) CheckRoot() error {
	path := a.Root.Path
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path || a.Root.Stamp.ID == "" {
		return errors.New("报告根目录已变化")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || imageIdentity(path, info) != a.Root.Stamp.ID {
		return errors.New("报告根目录已被替换")
	}
	return nil
}

// Create only a direct child of the original directory, through its handle.
func (a *Authorization) mkdir(path string) error {
	dir := filepath.Dir(path)
	if dir != a.Root.Path || a.Root.Stamp.ID == "" {
		return errors.New("报告根目录已变化")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.IsDir() || openedIdentity(f, info) != a.Root.Stamp.ID {
		return errors.New("报告根目录已被替换")
	}
	return root.Mkdir(filepath.Base(path), 0700)
}
