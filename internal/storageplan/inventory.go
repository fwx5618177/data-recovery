// Package storageplan inventories only operator-selected directories. It never
// discovers accounts, transmits data, or deletes original files.
package storageplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"data-recovery/internal/disk"
)

const (
	maxRoots     = 64
	maxColdFiles = 250000
	maxName      = 16384
)

type Inventory struct {
	Digest          string      `json:"digest"`
	RequiredParts   int         `json:"requiredParts"`
	Days            int         `json:"days"`
	Directories     []string    `json:"directories"`
	Files           int         `json:"files"`
	Bytes           int64       `json:"bytes"`
	ColdFiles       int         `json:"coldFiles"`
	ColdBytes       int64       `json:"coldBytes"`
	Access          AccessStats `json:"access"`
	Skipped         int         `json:"skipped"`
	Volumes         []Volume    `json:"volumes"`
	Categories      []Category  `json:"categories"`
	Cold            []Entry     `json:"cold"`
	Recommendations []string    `json:"recommendations"`
	TargetBindings  []string    `json:"targetBindings,omitempty"`
}

type Volume struct {
	Directory      string      `json:"directory"`
	Identity       string      `json:"identity,omitempty"`
	Access         AccessStats `json:"access"`
	TotalBytes     int64       `json:"totalBytes"`
	AvailableBytes int64       `json:"availableBytes"`
	Files          int         `json:"files"`
	Bytes          int64       `json:"bytes"`
	ColdBytes      int64       `json:"coldBytes"`
	CloudHint      string      `json:"cloudHint"`
}

type Category struct {
	Name      string `json:"name"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	ColdBytes int64  `json:"coldBytes"`
}

type Entry struct {
	Root       int    `json:"root"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	ModifiedNs int64  `json:"modifiedNs"`
	AccessedNs int64  `json:"accessedNs,omitempty"`
	Identity   string `json:"identity"`
	SHA256     string `json:"sha256,omitempty"`
}

// Reading a reviewed file may itself change its last access time.
func (e Entry) archiveMetadata() Entry {
	e.AccessedNs = 0
	return e
}

// digest binds the exact transfer scope, without free-space statistics,
// generated recommendations, time of analysis, or mutable access times.
func (inv *Inventory) digest() string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	_ = enc.Encode("storageplan/v2")
	_ = enc.Encode(inv.RequiredParts)
	_ = enc.Encode(inv.Days)
	_ = enc.Encode(inv.Directories)
	_ = enc.Encode(inv.TargetBindings)
	for _, e := range inv.Cold {
		_ = enc.Encode(e.archiveMetadata())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Analyze reads metadata only. It does not infer access frequency from mtime.
func Analyze(ctx context.Context, dirs []string, days int) (*Inventory, error) {
	if days < 1 || days > 36500 || len(dirs) < 1 || len(dirs) > maxRoots {
		return nil, errors.New("请选择 1–64 个独立目录和 1–36500 天的冷数据阈值")
	}
	inv := &Inventory{Days: days, RequiredParts: 3, Cold: []Entry{}, Categories: []Category{}}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		real, err := directory(dir)
		if err != nil {
			return nil, err
		}
		if overlaps(real, inv.Directories) {
			return nil, errors.New("来源目录不可重复或相互包含")
		}
		inv.Directories = append(inv.Directories, real)
	}
	now := time.Now()
	categories := map[string]*Category{}
	for i, dir := range inv.Directories {
		space, err := disk.GetFreeSpace(dir)
		if err != nil {
			return nil, err
		}
		v := Volume{Directory: dir, TotalBytes: space.Total, AvailableBytes: space.Available, CloudHint: cloudHint(dir)}
		if err = inv.scan(ctx, i, now, &v, categories); err != nil {
			return nil, err
		}
		inv.Access.add(v.Access)
		inv.Volumes = append(inv.Volumes, v)
	}
	for _, c := range categories {
		inv.Categories = append(inv.Categories, *c)
	}
	slices.SortFunc(inv.Categories, func(a, b Category) int {
		switch {
		case a.Bytes > b.Bytes:
			return -1
		case a.Bytes < b.Bytes:
			return 1
		default:
			return strings.Compare(a.Name, b.Name)
		}
	})
	inv.ColdFiles = len(inv.Cold)
	inv.Digest = inv.digest()
	inv.recommend()
	return inv, nil
}

func (inv *Inventory) scan(ctx context.Context, idx int, now time.Time, v *Volume, categories map[string]*Category) error {
	cutoff := now.Add(-time.Duration(inv.Days) * 24 * time.Hour)
	root, err := os.OpenRoot(v.Directory)
	if err != nil {
		return err
	}
	defer root.Close()
	base, err := root.Stat(".")
	if err != nil {
		return err
	}
	v.Identity, err = rootIdentity(root, v.Directory)
	if err != nil {
		return err
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		if !portable(name) || !eligible(info, base) || info.IsDir() != entry.IsDir() ||
			strings.HasSuffix(strings.ToLower(entry.Name()), ".icloud") {
			inv.Skipped++
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if info.IsDir() {
			return nil
		}
		size := info.Size()
		if size < 0 || size > math.MaxInt64-inv.Bytes {
			return errors.New("文件长度超出统计范围")
		}
		key := category(name)
		c := categories[key]
		if c == nil {
			c = &Category{Name: key}
			categories[key] = c
		}
		inv.Files++
		inv.Bytes += size
		v.Files++
		v.Bytes += size
		at := v.Access.observe(accessTime(info), cutoff, now, size)
		c.Files++
		c.Bytes += size
		mt := info.ModTime()
		if !mt.Before(cutoff) {
			return nil
		}
		if mt.IsZero() || !time.Unix(0, mt.UnixNano()).Equal(mt) {
			inv.Skipped++
			return nil
		}
		if len(inv.Cold) >= maxColdFiles {
			return errors.New("冷数据清单超过 25 万项，请拆分目录后重试")
		}
		id, err := identity(filepath.Join(v.Directory, filepath.FromSlash(name)), info, nil)
		if err != nil {
			return err
		}
		inv.Cold = append(inv.Cold, Entry{Root: idx, Path: name, Size: size, ModifiedNs: mt.UnixNano(), AccessedNs: at, Identity: id})
		inv.ColdBytes += size
		v.ColdBytes += size
		c.ColdBytes += size
		return nil
	})
	if err != nil {
		return err
	}
	here, err := os.Lstat(v.Directory)
	if err != nil || !os.SameFile(here, base) {
		return errChanged
	}
	return nil
}

func category(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".jpg", ".jpeg", ".png", ".heic", ".raw", ".dng", ".gif", ".webp", ".tiff":
		return "照片与图像"
	case ".mp4", ".mkv", ".mov", ".avi", ".m4v", ".flac", ".mp3", ".wav", ".m4a", ".aac":
		return "音视频"
	case ".doc", ".docx", ".xls", ".xlsx", ".pdf", ".ppt", ".pptx", ".csv", ".txt", ".md", ".odt", ".ods":
		return "文档与表格"
	case ".zip", ".tar", ".rar", ".7z", ".gz", ".zst", ".bak", ".img", ".iso", ".dmg", ".vhd", ".vhdx":
		return "归档与镜像"
	case ".db", ".sqlite", ".sql", ".sqlite3", ".mdb", ".db3":
		return "数据库"
	default:
		return "其他"
	}
}

// The hint reflects the selected path only. It is not a provider or sync check.
func cloudHint(dir string) string {
	for _, p := range strings.Split(filepath.ToSlash(dir), "/") {
		for _, vendor := range []string{"OneDrive", "Dropbox", "GoogleDrive", "Google Drive", "Nextcloud", "iCloud Drive", "com~apple~CloudDocs", "MEGA"} {
			if strings.EqualFold(p, vendor) || strings.HasPrefix(strings.ToLower(p), strings.ToLower(vendor)+" - ") ||
				strings.HasPrefix(strings.ToLower(p), strings.ToLower(vendor)+"-") {
				return vendor
			}
		}
	}
	return ""
}

func (inv *Inventory) recommend() {
	inv.Recommendations = nil
	inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("按修改时间超过 %d 天筛选候选文件，不能推断访问频率、实时负载或设备寿命。容量按目录所在卷列出，同卷空间不可重复相加。", inv.Days))
	inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("按系统最后访问时间估计，近期访问 %d 个文件，较早访问 %d 个，时间未知 %d 个。系统可能延迟或停记访问时间，备份和校验也可能刷新时间。这些估计不代表真实访问频率，不改变归档范围。", inv.Access.RecentFiles, inv.Access.ColdFiles, inv.Access.UnknownFiles))
	for i, v := range inv.Volumes {
		if v.TotalBytes <= 0 || v.AvailableBytes < 0 || v.AvailableBytes > v.TotalBytes {
			continue
		}
		// 20% free space is an explicit planning assumption, not a health threshold.
		if v.AvailableBytes < v.TotalBytes/5 {
			used := v.TotalBytes - v.AvailableBytes
			suggest := float64(used) / 0.8 / (1 << 30)
			inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("目录 %d 所在卷可用空间低于 20%%。按当前已用量和预留 20%% 空间估算，替换卷至少需要 %.0f GiB 可用总容量，尚未计入增长或冗余。", i+1, math.Ceil(suggest)))
		}
		if v.CloudHint != "" {
			inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("目录 %d 的路径看似 %s 同步目录，请在客户端确认同步状态和配额。", i+1, v.CloudHint))
		}
	}
	if len(inv.Categories) > 0 && inv.Bytes > 0 {
		c := inv.Categories[0]
		advice := "先记录增长速度和读写延迟，再核对主机接口、空余盘位与备份预算。"
		switch c.Name {
		case "音视频", "照片与图像", "归档与镜像":
			advice = "可优先评估大容量 HDD 或 NAS，保留独立备份，编辑中的文件放在本地 SSD。"
		case "数据库":
			advice = "可优先评估低延迟 SSD。数据库应先用应用自身的备份工具生成一致性快照。"
		}
		inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("所选目录按扩展名统计，%s占 %.1f%%。%s", c.Name, 100*float64(c.Bytes)/float64(inv.Bytes), advice))
	}
	if inv.ColdFiles > 0 {
		mode := "恢复需要全部三份分片和口令"
		if inv.RequiredParts == 2 {
			mode = "恢复需要三份分片中的任意两份和口令"
		}
		inv.Recommendations = append(inv.Recommendations, fmt.Sprintf("冷数据候选 %.2f GiB。%s，三个目标各预留约 %.2f GiB 及封装空间。归档不会删除原件或直接释放空间。", float64(inv.ColdBytes)/(1<<30), mode, float64(inv.ColdBytes)/float64(inv.RequiredParts)/(1<<30)))
	}
	if inv.Skipped > 0 {
		inv.Recommendations = append(inv.Recommendations, "已跳过链接、特殊文件、已识别的云占位项或不可移植路径。跳过目录时不统计其内容。")
	}
}

func portable(name string) bool {
	if len(name) > maxName || !utf8.ValidString(name) || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:\x00") {
		return false
	}
	for _, p := range strings.Split(name, "/") {
		if !filepath.IsLocal(p) || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") {
			return false
		}
	}
	return true
}

// Require real, non-device directories. Accept only the macOS system aliases
// used for /var and /tmp, never links inside the user's selected tree.
func directory(path string) (string, error) {
	if strings.TrimSpace(path) == "" || runtime.GOOS == "windows" && strings.HasPrefix(filepath.ToSlash(path), "//") || disk.IsDevicePath(path) || !utf8.ValidString(path) {
		return "", errors.New("请选择本地目录")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" && (strings.HasPrefix(abs, "/var/") || strings.HasPrefix(abs, "/tmp/") || abs == "/tmp" || abs == "/var") {
		abs = "/private" + abs
	}
	if !samePath(abs, resolved) || disk.IsDevicePath(resolved) {
		return "", errors.New("不接受目录链接或设备")
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !eligible(info, info) {
		return "", errors.New("目录不是本地可用的普通目录")
	}
	return resolved, nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
func overlaps(path string, others []string) bool {
	for _, other := range others {
		a, b := path, other
		if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
			a, b = strings.ToLower(a), strings.ToLower(b)
		}
		for _, pair := range [][2]string{{a, b}, {b, a}} {
			rel, e := filepath.Rel(pair[0], pair[1])
			if e == nil && filepath.IsLocal(rel) {
				return true
			}
		}
	}
	return false
}
