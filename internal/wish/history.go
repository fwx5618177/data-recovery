package wish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/volumeload"
)

// Snapshots hold counters only. No file names, serials or original paths.
type Snapshot struct {
	Schema             string    `json:"schema"`
	At                 time.Time `json:"at"`
	Scope              string    `json:"scope"`
	Days               int       `json:"days"`
	Files              int       `json:"files"`
	Bytes              int64     `json:"bytes"`
	ColdBytes          int64     `json:"coldBytes"`
	RecentAccessBytes  int64     `json:"recentAccessBytes"`
	UnknownAccessBytes int64     `json:"unknownAccessBytes"`
	Skipped            int       `json:"skipped"`
	PeakBps            *float64  `json:"busiestSampleBps,omitempty"`
	Digest             string    `json:"digest"`
}

const historySchema = "data-recovery.observation/v1"

func (s Snapshot) integrity() string {
	s.Digest = ""
	b, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func snapshot(inv *storageplan.Inventory, readings []volumeload.Reading, now time.Time) Snapshot {
	s := Snapshot{Schema: historySchema, At: now.UTC(), Days: inv.Days, Files: inv.Files, Bytes: inv.Bytes, ColdBytes: inv.ColdBytes,
		RecentAccessBytes: inv.Access.RecentBytes, UnknownAccessBytes: inv.Access.UnknownBytes, Skipped: inv.Skipped}
	ids := make([]string, len(inv.Volumes))
	for i, v := range inv.Volumes {
		ids[i] = v.Identity
	}
	slices.Sort(ids)
	s.Scope = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(ids, ","))))
	for _, r := range readings {
		if r.Available && r.TotalBps != nil && (s.PeakBps == nil || *s.PeakBps < *r.TotalBps) {
			s.PeakBps = r.TotalBps
		}
	}
	s.Digest = s.integrity()
	return s
}

type ObservationLog struct {
	Directory string   `json:"directory"`
	Samples   int      `json:"samples"`
	Latest    Snapshot `json:"latest"`
	Status    string   `json:"status"`
}

// Monitor is intentionally a foreground job. Every completed measurement
// survives cancellation. Never silently follow a remounted or replaced root.
func Monitor(ctx context.Context, dirs []string, days int, output string, count int, interval time.Duration, load bool) (*ObservationLog, error) {
	if count < 1 || count > 4096 || interval < time.Minute || interval > 31*24*time.Hour || output == "" {
		return nil, errors.New("请指定新目录，1–4096 次采样，间隔 1 分钟至 31 天")
	}
	path, binding, err := storageplan.PreviewDestination(output)
	if err != nil {
		return nil, err
	}
	var root *os.Root
	var originals []string
	var log *ObservationLog
	for n := 0; n < count; n++ {
		if n > 0 {
			select {
			case <-ctx.Done():
				return log, ctx.Err()
			case <-time.After(interval):
			}
			for i, dir := range dirs {
				id, e := storageplan.DirectoryIdentity(dir)
				if e != nil || id != originals[i] {
					return log, errors.New("监测目录已变化，停止采样")
				}
			}
		}
		inv, e := storageplan.Analyze(ctx, dirs, days)
		if e != nil {
			return log, e
		}
		if n == 0 {
			for _, v := range inv.Volumes {
				src, dst := v.Directory, path
				if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
					src, dst = strings.ToLower(src), strings.ToLower(dst)
				}
				rel, e := filepath.Rel(src, dst)
				if e == nil && (rel == "." || filepath.IsLocal(rel)) {
					return nil, errors.New("观测输出必须在统计范围之外")
				}
				originals = append(originals, v.Identity)
			}
			root, err = storageplan.CreateDestination(path, binding)
			if err != nil {
				return nil, err
			}
			defer root.Close()
			log = &ObservationLog{Directory: path, Status: "incomplete"}
		}
		var rows []volumeload.Reading
		if load {
			rows = volumeload.Sample(ctx, inv.Directories)
		}
		if err := ctx.Err(); err != nil {
			return log, err
		}
		for i, v := range inv.Volumes {
			id, e := storageplan.DirectoryIdentity(dirs[i])
			if e != nil || id != originals[i] || id != v.Identity {
				return log, errors.New("统计期间目录已变化")
			}
		}
		s := snapshot(inv, rows, time.Now())
		if err := saveSnapshot(root, s, n+1); err != nil {
			return log, err
		}
		log.Latest = s
		log.Samples++
	}
	log.Status = "complete"
	return log, nil
}

func saveSnapshot(root *os.Root, s Snapshot, n int) error {
	// Write a complete, synced sample before publishing the final name.
	// Link is exclusive even if another process creates the target meanwhile.
	const stage = ".sample-pending"
	final := fmt.Sprintf("sample-%04d.json", n)
	f, err := root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	st, e := f.Stat()
	err = json.NewEncoder(f).Encode(s)
	if err = errors.Join(e, err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if current, e := root.Lstat(stage); e != nil || !current.Mode().IsRegular() || !os.SameFile(current, st) {
		return errors.New("快照输出已变化")
	}
	if err = root.Link(stage, final); err != nil {
		if errors.Is(err, os.ErrExist) {
			return err
		}
		if err = copySnapshotExclusive(root, final, s); err != nil {
			return err
		}
	}
	return root.Remove(stage)
}

// FAT and exFAT cannot link. Re-encode the bounded in-memory snapshot
// rather than reopening a staging file. A torn copy fails history validation.
func copySnapshotExclusive(root *os.Root, final string, s Snapshot) error {
	f, err := root.OpenFile(final, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(s)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	got, err := readObservation(root, final)
	if err != nil || got.Digest != s.Digest {
		return errors.New("观测快照回读失败")
	}
	return nil
}

type Trend struct {
	Samples      int      `json:"samples"`
	First        Snapshot `json:"first"`
	Last         Snapshot `json:"last"`
	MaxSampleBps *float64 `json:"maxSampleBps,omitempty"`
	LoadSamples  int      `json:"loadSamples"`
	Change       int64    `json:"changeBytes"`
	ColdChange   int64    `json:"coldChangeBytes"`
	Months       int      `json:"months"`
	TargetBytes  int64    `json:"targetBytes"`
	Projected    bool     `json:"projected"`
	Basis        string   `json:"basis"`
	Quotes       []Quote  `json:"quotes"`
	Ignored      int      `json:"ignored"`
}

func readObservation(root *os.Root, name string) (Snapshot, error) {
	var s Snapshot
	fi, e := root.Lstat(name)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 || fi.Size() <= 0 {
		return s, errors.New("目录中存在无效观测文件")
	}
	f, e := safefile.OpenNoFollow(filepath.Join(root.Name(), name))
	if e != nil {
		return s, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(fi, st) {
		return s, errors.New("快照身份已变化")
	}
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || int64(len(b)) != fi.Size() || json.Unmarshal(b, &s) != nil {
		return s, errors.New("快照无法读取")
	}
	canonical, _ := json.Marshal(s)
	_, err := hex.DecodeString(s.Scope)
	if err != nil || len(s.Scope) != 64 || s.Schema != historySchema || !bytes.Equal(bytes.TrimSpace(b), canonical) || s.Digest != s.integrity() ||
		s.At.IsZero() || s.At.After(time.Now().Add(time.Minute)) || s.Files < 0 || s.Skipped < 0 || s.Days < 1 || s.Days > 36500 || s.Bytes < 0 ||
		s.ColdBytes < 0 || s.ColdBytes > s.Bytes || s.UnknownAccessBytes < 0 || s.RecentAccessBytes < 0 || s.RecentAccessBytes > s.Bytes-s.UnknownAccessBytes || s.PeakBps != nil && *s.PeakBps < 0 {
		return s, errors.New("观测快照无效或摘要不符")
	}
	return s, nil
}

func History(ctx context.Context, paths []string, months int, quotes string) (*Trend, error) {
	if len(paths) == 0 || len(paths) > 4096 || months < 1 || months > 60 {
		return nil, errors.New("请指定观测目录及 1–60 个月的规划周期")
	}
	var all []Snapshot
	for _, path := range paths {
		if _, err := storageplan.DirectoryIdentity(path); err != nil {
			return nil, errors.New("请选择有效的本地观测目录")
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return nil, errors.New("请选择本地观测目录")
		}
		root, e := os.OpenRoot(filepath.Clean(path) + string(filepath.Separator) + ".")
		if e != nil {
			return nil, e
		}
		opened, err := root.Stat(".")
		if err != nil || !os.SameFile(info, opened) {
			_ = root.Close()
			return nil, errors.New("观测根目录已更换")
		}
		batch, e := readSamples(ctx, root)
		_ = root.Close()
		if end, err := os.Lstat(path); err != nil || !os.SameFile(end, opened) {
			return nil, errors.New("读取时观测目录已变化")
		}
		if e != nil {
			return nil, e
		}
		if len(all)+len(batch) > 4096 {
			return nil, errors.New("观测次数超出 4096")
		}
		all = append(all, batch...)
	}
	return trend(all, months, quotes)
}

func readSamples(ctx context.Context, root *os.Root) ([]Snapshot, error) {
	var out []Snapshot
	for n := 1; n <= 4097; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := fmt.Sprintf("sample-%04d.json", n)
		if _, err := root.Lstat(name); os.IsNotExist(err) {
			break
		}
		s, e := readObservation(root, name)
		if e != nil {
			return nil, e
		}
		out = append(out, s)
	}
	dir, e := root.Open(".")
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	names, e := dir.Readdirnames(4100)
	// An interrupted write may leave staging bytes. They are never opened.
	names = slices.DeleteFunc(names, func(n string) bool { return n == ".sample-pending" })
	if e != nil || len(out) == 0 || len(names) != len(out) {
		return nil, errors.New("观测目录为空、含有额外文件或编号不连续")
	}
	return out, nil
}

func trend(all []Snapshot, months int, quotes string) (*Trend, error) {
	if len(all) < 2 {
		return nil, errors.New("至少需要两次观测")
	}
	slices.SortFunc(all, func(a, b Snapshot) int { return a.At.Compare(b.At) })
	first, last := all[0], all[len(all)-1]
	t := &Trend{Samples: len(all), First: first, Last: last, Months: months, Change: last.Bytes - first.Bytes, ColdChange: last.ColdBytes - first.ColdBytes, Quotes: []Quote{}}
	duration := last.At.Sub(first.At)
	covered := duration >= 24*time.Hour
	for i, s := range all {
		if s.Scope != first.Scope || s.Days != first.Days || i > 0 && !s.At.After(all[i-1].At) {
			return nil, errors.New("监测范围、天数不一致或观测时间重复")
		}
		if s.Skipped != 0 {
			covered = false
		}
		if s.PeakBps != nil {
			t.LoadSamples++
			if t.MaxSampleBps == nil || *t.MaxSampleBps < *s.PeakBps {
				t.MaxSampleBps = s.PeakBps
			}
		}
	}
	estimate := float64(last.Bytes)
	t.Basis = "观测跨度不足 24 小时或有跳过项，仅按最新可见数据预留 25% 空间，未外推增长。"
	if covered {
		estimate += float64(max(t.Change, 0)) * float64(months) * 30 * 24 / duration.Hours()
		t.Projected = true
		t.Basis = "按首尾净增长线性估算，下降按零增长，每月 30 天，为一份独立副本预留 25% 空间。"
	}
	t.Basis += "负载值仅取各次观测中最忙的单个设备或卷，不代表实际峰值。"
	target := math.Ceil(estimate * 1.25)
	if target >= math.MaxInt64 {
		return nil, errors.New("预计容量过大")
	}
	t.TargetBytes = int64(target)
	if quotes != "" {
		view := StorageReview{TargetBytes: t.TargetBytes}
		if err := view.compare(quotes, time.Now()); err != nil {
			return nil, err
		}
		t.Quotes, t.Ignored = view.Quotes, view.Ignored
	}
	return t, nil
}
