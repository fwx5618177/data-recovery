package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surfaceimport"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/volumeload"
	"data-recovery/internal/wish"
)

type namedGrant struct {
	path string
	info os.FileInfo
}

type catalogGrant struct {
	namedGrant
	digest string
}

// On Windows os.Stat may defer loading the file ID until a later SameFile
// call. Capture it from an open handle when granting access.
func directoryInfo(path string) (os.FileInfo, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.IsDir() || !(namedGrant{path, info}).current() {
		return nil, errors.New("授权目录已改变")
	}
	return info, nil
}

func (g namedGrant) current() bool {
	p, err := filepath.EvalSymlinks(g.path)
	if err != nil || p != g.path {
		return false
	}
	fi, err := os.Lstat(p)
	return err == nil && os.SameFile(g.info, fi) && (fi.IsDir() || fi.Mode().IsRegular() && fi.Size() == g.info.Size() && fi.ModTime().Equal(g.info.ModTime()))
}

func (s *mcpSession) addInventory(path string) error {
	if len(s.inventory) >= 64 || strings.TrimSpace(path) == "" || disk.IsDevicePath(path) {
		return errors.New("需要明确的库存目录，最多 64 个")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	p, err := filepath.EvalSymlinks(abs)
	if err != nil || disk.IsDevicePath(p) {
		return errors.New("库存目录不可用")
	}
	info, err := directoryInfo(p)
	if err != nil {
		return errors.New("库存授权仅接受已有目录")
	}
	for _, g := range s.inventory {
		if os.SameFile(g.info, info) {
			return errors.New("库存目录重复")
		}
	}
	s.inventory = append(s.inventory, namedGrant{p, info})
	return nil
}

func (s *mcpSession) setCatalog(path string) error {
	if !filepath.IsLocal(path) || strings.ContainsAny(path, ":\x00") {
		return errors.New("报告路径须位于报告根目录之内")
	}
	p := filepath.Join(s.root, path)
	fi, e := os.Lstat(p)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > 512<<20 {
		return errors.New("授权的扫描报告必须为不超过 512 MiB 的普通文件")
	}
	g := &catalogGrant{namedGrant: namedGrant{p, fi}}
	if !g.current() {
		return errors.New("拒绝链接或替换的扫描报告")
	}
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(fi, info) || !info.Mode().IsRegular() {
		return errors.New("授权报告已替换")
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, fi.Size()+1))
	if err != nil || n != fi.Size() || !g.current() || s.validateRoot() != nil {
		return errors.New("授权报告在读取期间发生变化")
	}
	g.digest = hex.EncodeToString(h.Sum(nil))
	s.catalog = g
	return nil
}

// The MCP client cannot ask for arbitrary paths, dispatch file recovery,
// receive archive passwords, or approve writes by returning a model response.
func (s *mcpSession) review(name string, args mcpArgs) (any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	switch name {
	case "wish_plan":
		return nonNil(wish.Build(ctx, args.Request, "", time.Now()))
	case "surface_verify":
		dir, e := s.resolve(args.Batch, true)
		if e != nil {
			return nil, e
		}
		return nonNil(surfaceimport.Verify(dir, args.SHA256))
	case "wish_candidates":
		if s.catalog == nil || !s.catalog.current() {
			return nil, errors.New("未授权该报告或文件已变化，请重新配置 --catalog")
		}
		p, err := wish.Build(ctx, args.Request, "", time.Now())
		if err != nil {
			return nil, err
		}
		q, err := p.Query("")
		if err != nil {
			return nil, err
		}
		review, err := targetrecovery.Find(ctx, s.catalog.path, q)
		if err != nil || review.ReportSHA256 != s.catalog.digest || !s.catalog.current() || s.validateRoot() != nil {
			return nil, errors.New("扫描报告无效或已变更，请核查授权")
		}
		if _, err = p.Query(review.Source); err != nil {
			return nil, err
		}
		return review, nil
	case "storage_summary":
		if args.Load && !s.allowLoad {
			return nil, errors.New("未授权 I/O 采样，需服务启动时明确指定 --allow-load 和 --inventory")
		}
		var dirs []string
		for _, id := range args.Directories {
			if id < 1 || id > len(s.inventory) || !s.inventory[id-1].current() {
				return nil, errors.New("目录未授权或已更换，请检查 --inventory")
			}
			dirs = append(dirs, s.inventory[id-1].path)
		}
		if args.Days == 0 {
			args.Days = 180
		}
		view, err := wish.ReviewStorage(ctx, dirs, args.Days, "", nil)
		if err != nil {
			return nil, errors.New("无法在授权范围内完成统计，请检查重复目录、权限或超时")
		}
		for i, id := range args.Directories {
			if !s.inventory[id-1].current() {
				return nil, errors.New("库存授权发生变化")
			}
			view.Inventory.Volumes[i].Directory = ""
			view.Inventory.Volumes[i].Identity = ""
			view.Inventory.Volumes[i].Access.LastAccessNs = 0
		}
		inv := view.Inventory
		inv.Access.LastAccessNs = 0
		out := object{
			"access":      inv.Access,
			"directories": args.Directories, "days": args.Days,
			"files": inv.Files, "bytes": inv.Bytes, "coldFiles": inv.ColdFiles, "coldBytes": inv.ColdBytes,
			"skipped": inv.Skipped, "volumes": inv.Volumes, "categories": inv.Categories,
			"targetBytes": view.TargetBytes, "basis": view.Basis, "recommendations": inv.Recommendations,
		}
		if s.offers != nil {
			view.CompareOffers(s.offers, time.Now())
			out["quotes"], out["ignored"] = view.Quotes, view.Ignored
		}
		if args.Load {
			sample := s.sampleLoad
			if sample == nil {
				sample = volumeload.Sample
			}
			load, err := s.summarizeLoad(args.Directories, sample(ctx, dirs))
			if err != nil {
				return nil, err
			}
			out["load"] = load
		}
		return out, nil
	}
	return nil, errors.New("不支持的工具")
}
