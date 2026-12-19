package surfacebatch

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"data-recovery/internal/surface"
)

// A small snapshot per previously started item is carried into the new
// directory before publishing its task. Thus cancelling a continuation before
// the queue drains does not discard the earlier rounds or repeat old work.
// Original and Options.ResumeFrom are provenance only, never paths to follow.
type step struct {
	Action   string `json:"action"`
	Original string `json:"original,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Digest   string `json:"digest,omitempty"`
	snapshot string
}

func seedDir(root string, i int) string {
	return filepath.Join(root, ".previous", fmt.Sprintf("%03d", i+1))
}

// Persist an explicitly selected single-disk checkpoint before publishing the
// new task. If the process dies before its first progress write, the next
// batch can still use this exact cursor without reopening an old path.
func (s *resumeState) prepareSingle(p *Request) error {
	path, err := filepath.Abs(p.Opt.ResumeFrom)
	if err != nil {
		return err
	}
	s.dir, err = filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	if rel, e := filepath.Rel(s.dir, resolveParent(p.Root)); e == nil && (rel == "." || filepath.IsLocal(rel)) {
		return errors.New("续扫输出必须位于原断点目录外")
	}
	s.guard, err = surface.WatchDirectory(s.dir)
	if err != nil {
		return err
	}
	r, err := surface.LoadCheckpoint(filepath.Join(s.dir, filepath.Base(path)))
	if err != nil {
		return err
	}
	s.lock, err = surface.ClaimDirectory(s.dir, false)
	if err != nil {
		return err
	}
	opt, prev := p.optionsAt(0), r.Options
	opt.ResumeFrom, prev.ResumeFrom = "", ""
	if r.Source != p.Paths[0] || opt != prev || r.IsDevice && opt.ExpectedFingerprint() != "" && r.Fingerprint != opt.ExpectedFingerprint() {
		return errors.New("断点来源、序列号或检测参数与请求不一致")
	}
	// A single checkpoint can originate at any position in a previous batch.
	r.ID = p.Prefix + "-01"
	r.Grade = r.Assess()
	digest, err := snapshotDigest(r)
	if err != nil {
		return err
	}
	s.seed = r
	s.steps = []step{{Action: "resumed", Original: s.dir, Digest: digest, snapshot: filepath.Join(seedDir(p.Root, 0), "progress.json")}}
	return s.guard.Check()
}

func (s *resumeState) prepare(p *Request, previous *batchPlan) error {
	header, err := readTask(s.dir, true)
	if err != nil {
		return err
	}
	index := map[string]Item{}
	for _, it := range header.Items {
		if _, ok := index[it.ID]; ok {
			return errors.New("原批次索引编号重复")
		}
		index[it.ID] = it
	}
	for i, path := range p.Paths {
		id := fmt.Sprintf("%s-%02d", p.Prefix, i+1)
		it, ok := index[id]
		if ok {
			if it.Source != path {
				return fmt.Errorf("第 %d 项原始索引来源不匹配", i+1)
			}
			delete(index, id)
		}
		st, err := s.inspect(i, id, p, previous, it)
		if err != nil {
			return fmt.Errorf("无法核对第 %d 项: %w", i+1, err)
		}
		s.steps = append(s.steps, st)
	}
	if len(index) != 0 {
		return errors.New("批次索引中存在计划外的编号")
	}
	return s.guard.Check()
}

func (s *resumeState) inspect(i int, id string, p *Request, plan *batchPlan, it Item) (step, error) {
	dir := filepath.Join(s.dir, fmt.Sprintf("%03d", i+1))
	if fi, e := os.Lstat(dir); e == nil {
		if !fi.IsDir() {
			return step{}, errors.New("原始记录目录被替换")
		}
		// progress.json can be newer than pass-XX.json and precedes result.json.
		// A crash before final report export must not force a completed disk reread.
		for _, name := range []string{"result.json", "progress.json"} {
			path := filepath.Join(dir, name)
			if _, e = os.Lstat(path); e != nil {
				if !os.IsNotExist(e) {
					return step{}, e
				}
				continue
			}
			r, digest, e := snapshot(path)
			if e != nil {
				return step{}, e
			}
			if it.ID != "" && (it.Status != r.Status || it.Pass != r.Pass || it.ReadBytes != r.Read || it.Errors != r.Errors || it.Risk != r.Risk()) {
				return step{}, errors.New("读取记录与批次索引不一致")
			}
			// A second cancellation during source preflight can publish a
			// placeholder before the old cursor was loaded. Keep the saved seed.
			if r.Status == "cancelled" && r.Size == 0 && !r.Risk() && r.PeakTemp < 60 && len(plan.Carry) > 0 && plan.Carry[i].Action == "resumed" && r.Source == p.Paths[i] && r.ID == id {
				return s.carryStep(i, id, p, plan.Carry[i])
			}
			st := step{Original: dir, snapshot: path, Digest: digest}
			if it.Disposition == "reused" || it.Disposition == "blocked" {
				st.Original = it.PreviousDirectory
			}
			return classify(st, p, i, id, r)
		}
		// Any existing logs without a progress snapshot may hide media errors.
		// Never convert an ambiguous in-flight job into an unmeasured request.
		entries, e := os.ReadDir(dir)
		if e != nil {
			return step{}, e
		}
		for _, ent := range entries {
			if ent.Name() == ".surface.lock" {
				continue
			}
			if logName(ent.Name(), plan.Opt.Passes) {
				if info, e := ent.Info(); e == nil && info.Mode().IsRegular() && info.Size() == 0 {
					continue
				}
			}
			return step{}, errors.New("缺少已启动任务的进度快照，拒绝自动重读")
		}
	} else if !os.IsNotExist(e) {
		return step{}, e
	}
	if it.ID != "" {
		if it.Status == "failed" || it.Risk || it.Errors > 0 {
			return step{Original: dir, Action: "blocked", Reason: "上次检测失败，未自动重试"}, nil
		}
		return step{}, errors.New("缺少批次索引对应的原始记录")
	}
	if len(plan.Carry) > 0 {
		st := plan.Carry[i]
		if st.Digest != "" {
			return s.carryStep(i, id, p, st)
		}
		if st.Action == "blocked" {
			return st, nil
		}
		if st.Action != "pending" {
			return step{}, errors.New("之前的批次计划缺少断点")
		}
	}
	return step{Original: dir, Action: "pending"}, nil
}

// A process may die between opening the next round's empty logs and
// publishing progress. Only these exact names may be ignored when empty.
func logName(name string, passes int) bool {
	for pass := 1; pass <= max(passes, 1); pass++ {
		prefix := ""
		if pass > 1 {
			prefix = fmt.Sprintf("pass-%02d-", pass)
		}
		if name == prefix+"blocks.jsonl" || name == prefix+"anomalies.jsonl" {
			return true
		}
	}
	return false
}

func (s *resumeState) carryStep(i int, id string, p *Request, st step) (step, error) {
	prev := seedDir(s.dir, i)
	if resolved, e := filepath.EvalSymlinks(prev); e != nil || resolved != prev {
		return step{}, errors.New("前次断点快照目录不可用")
	}
	st.snapshot = filepath.Join(prev, "progress.json")
	r, d, e := snapshot(st.snapshot)
	if e != nil || d != st.Digest {
		return step{}, errors.New("之前的断点快照已变化")
	}
	return classify(st, p, i, id, r)
}

func classify(st step, p *Request, i int, id string, r *surface.Result) (step, error) {
	opt, old := p.optionsAt(i), r.Options
	old.ResumeFrom = ""
	if old != opt || r.Source != p.Paths[i] || r.ID != id || r.Pass < 1 || r.Pass > max(opt.Passes, 1) || len(r.History) != r.Pass-1 {
		return step{}, errors.New("来源、编号、轮次或检测参数与原计划不匹配")
	}
	for index, h := range r.History {
		if h.Pass != index+1 || h.ReadBytes <= 0 || h.Errors != 0 {
			return step{}, errors.New("历史轮次记录不完整或存在读取错误")
		}
	}
	st.Action, st.Reason = "blocked", "原任务存在读取错误、设备风险或检测失败，未自动重试"
	if r.Status == "failed" || r.Errors > 0 || r.Risk() || r.PeakTemp >= 60 {
		return st, nil
	}
	if r.Status == "cancelled" && r.Size == 0 && r.Pass == 1 && r.Blocks == 0 {
		return step{Original: st.Original, Action: "pending"}, nil
	}
	if r.Fingerprint == "" || r.IsDevice && r.Fingerprint != opt.ExpectedFingerprint() {
		return step{}, errors.New("缺少可核对的来源指纹")
	}
	if !r.IsDevice && r.Size > 0 && r.Size != p.images[i].Size {
		return step{}, errors.New("记录中的镜像容量与原计划不一致")
	}
	st.Reason = ""
	switch r.Status {
	case "complete", "partial":
		if r.Pass == max(1, opt.Passes) {
			st.Action = "reused"
			return st, nil
		}
	case "cancelled":
		for _, v := range r.Retests {
			if v.Error != "" {
				st.Reason = "上次复测中存在读取错误，未自动重试"
				return st, nil
			}
		}
	default:
		return step{}, errors.New("不支持的断点状态")
	}
	st.Action = "resumed"
	return st, nil
}

// Snapshot paths are always derived from the explicitly selected batch and
// numeric item position, never from saved source or previous-directory fields.
func snapshot(path string) (*surface.Result, string, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	var r surface.Result
	if err = decodeFile(root, filepath.Base(path), &r, 1<<20); err != nil {
		return nil, "", err
	}
	if r.Status == "running" {
		r.Status, r.Error = "cancelled", "检测进程中断"
		if err := r.VerifyInterruptedLog(path); err != nil {
			r.Status, r.Error = "failed", err.Error()
		}
		// No finish time was published. Retain a deterministic bounded estimate.
		r.Finished = r.Started.Add(r.Duration)
	}
	if err = r.Validate(); err != nil {
		return nil, "", err
	}
	r.Grade = r.Assess()
	digest, err := snapshotDigest(&r)
	return &r, digest, err
}

func snapshotDigest(r *surface.Result) (string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func (st step) load() (*surface.Result, error) {
	r, digest, err := snapshot(st.snapshot)
	if err != nil || digest != st.Digest {
		return nil, errors.New("原始读测记录已变化，停止自动执行")
	}
	return r, nil
}

func saveSeed(dir string, r *surface.Result) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock, err := surface.ClaimDirectory(dir, true)
	if err != nil {
		return err
	}
	defer lock.Close()
	return surface.SaveJSON(filepath.Join(dir, "progress.json"), r)
}

func (p *Request) replay(ctx context.Context, dir string, st step, progress func(*surface.Result) error) (*surface.Result, error) {
	if st.snapshot == "" {
		return nil, nonempty(st.Reason)
	}
	r, err := st.load()
	if err != nil {
		return nil, err
	}
	return r, errors.Join(p.publish(ctx, dir, r, progress), nonempty(st.Reason))
}

func (p *Request) publish(ctx context.Context, dir string, r *surface.Result, progress func(*surface.Result) error) error {
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	return errors.Join(surface.SaveJSON(filepath.Join(dir, "progress.json"), r), surface.Export(ctx, dir, r, p.PDF), progress(r))
}
