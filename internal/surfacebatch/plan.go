package surfacebatch

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
)

// plan.json is committed before task.json or any source measurements. It
// records every input, including entries still awaiting a worker. Path fields
// in a loaded plan must never be used to open a source on their own.
type batchPlan struct {
	Schema    string          `json:"schema"`
	Prefix    string          `json:"prefix"`
	Paths     []string        `json:"paths"`
	Serials   []string        `json:"serials,omitempty"`
	DeviceIDs []string        `json:"deviceIds,omitempty"`
	Images    []imageStamp    `json:"images"`
	Opt       surface.Options `json:"options"`
	PDF       bool            `json:"pdf"`
	Jobs      int             `json:"jobs"`
	Carry     []step          `json:"carry,omitempty"`
}

const planSchema = "data-recovery.surface-plan/v1"

// File identity, size and mtime protect a queued image. The scanner also
// compares a sampled fingerprint before using any prior measured offsets.
type imageStamp struct {
	ID       string      `json:"id,omitempty"`
	Size     int64       `json:"size"`
	Modified int64       `json:"modified"`
	Original os.FileInfo `json:"-"`
}

func stamp(path string) imageStamp {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return imageStamp{}
	}
	return imageStamp{ID: imageIdentity(path, fi), Size: fi.Size(), Modified: fi.ModTime().UnixNano(), Original: fi}
}
func (s imageStamp) matches(path string) bool {
	t := stamp(path)
	if t.Original == nil || s.Size != t.Size || s.Modified != t.Modified {
		return false
	}
	if s.Original != nil {
		return os.SameFile(s.Original, t.Original)
	}
	// After a process restart there is no open handle to compare. Refuse to
	// schedule a queued image when its persistent file identity is unavailable.
	return s.ID != "" && s.ID == t.ID
}

type resumeState struct {
	dir   string
	lock  *os.File
	guard *surface.Directory
	steps []step
	seed  *surface.Result
}

func (s *resumeState) close() {
	if s.lock != nil {
		_ = s.lock.Close()
	}
	if s.guard != nil {
		_ = s.guard.Close()
	}
}

// Match the longest existing ancestor, even if the already-measured image was
// removed or the requested output has not been created.
func resolveParent(path string) string {
	ancestor := filepath.Clean(path)
	for {
		if resolved, err := filepath.EvalSymlinks(ancestor); err == nil {
			tail, e := filepath.Rel(ancestor, path)
			if e == nil {
				return filepath.Join(resolved, tail)
			}
		}
		next := filepath.Dir(ancestor)
		if ancestor == next {
			return path
		}
		ancestor = next
	}
}

func planDigest(p *batchPlan) (string, []byte, error) {
	b, err := json.Marshal(p)
	if err != nil || len(b)+1 > maxIndexBytes {
		return "", nil, errors.New("批次计划序列化失败或太大")
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), append(b, '\n'), nil
}

func openPlan(dir string) (*resumeState, *batchPlan, error) {
	if dir == "" || disk.IsDevicePath(dir) {
		return nil, nil, errors.New("请选择原始批次目录")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil || disk.IsDevicePath(dir) {
		return nil, nil, errors.New("无法解析原始批次目录")
	}
	s := &resumeState{dir: dir}
	ok := false
	defer func() {
		if !ok {
			s.close()
		}
	}()
	s.guard, err = surface.WatchDirectory(dir)
	if err != nil {
		return nil, nil, err
	}
	s.lock, err = surface.ClaimDirectory(dir, false)
	if err != nil {
		return nil, nil, fmt.Errorf("批次仍在运行或缺少原始锁: %w", err)
	}
	info, err := readTask(dir, false)
	if err != nil {
		return nil, nil, err
	}
	switch info.Status {
	case "cancelled", "stale", "running", "paused":
	default:
		return nil, nil, errors.New("仅中断批次允许续扫，已完成或失败的任务请查看现有记录")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	var plan batchPlan
	if err = decodeFile(root, "plan.json", &plan, maxIndexBytes); err != nil {
		return nil, nil, fmt.Errorf("缺少可用的原批次计划: %w", err)
	}
	digest, _, err := planDigest(&plan)
	n := len(plan.Paths)
	if err != nil || info.PlanSHA256 != digest || plan.Schema != planSchema || n != info.Requested || len(plan.Images) != n ||
		len(plan.Serials) != 0 && len(plan.Serials) != n || len(plan.Carry) != 0 && len(plan.Carry) != n || plan.Opt.Validate() != nil ||
		plan.Opt.ResumeFrom != "" || plan.Jobs < 1 || plan.Jobs > 8 || plan.Prefix == "" {
		return nil, nil, errors.New("批次计划与任务记录不一致")
	}
	// Single-device requests used to keep the serial only in Options. Verify
	// the original digest first, then expose one consistent list to all callers.
	if err = plan.normalizeDeviceIDs(); err != nil {
		return nil, nil, err
	}
	plan.Serials, err = effectiveSerials(plan.Paths, plan.Serials, plan.Opt.Serial)
	if err != nil {
		return nil, nil, err
	}
	if err = s.guard.Check(); err != nil {
		return nil, nil, err
	}
	ok = true
	return s, &plan, nil
}

// LoadPlan inspects configuration only. It returns no output path or callback.
// Run requires an explicit list of confirmed paths and serials.
func LoadPlan(dir string) (Request, error) {
	state, plan, err := openPlan(dir)
	if err != nil {
		return Request{}, err
	}
	defer state.close()
	return Request{Prefix: plan.Prefix, Paths: plan.Paths, Serials: plan.Serials, DeviceIDs: plan.DeviceIDs, Opt: plan.Opt, Jobs: plan.Jobs, PDF: plan.PDF}, nil
}

func checkDeviceIDs(paths, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if len(ids) != len(paths) {
		return errors.New("设备标识与来源数量不一致")
	}
	seen := make(map[string]bool)
	for i, id := range ids {
		if id == "" {
			continue
		}
		if !disk.IsDevicePath(paths[i]) || !disk.ValidDeviceID(id) || seen[id] {
			return fmt.Errorf("第 %d 项硬件标识无效或重复，同一块硬盘只能选择一次", i+1)
		}
		seen[id] = true
	}
	return nil
}

func (p *batchPlan) normalizeDeviceIDs() error {
	ids, err := effectiveSerials(p.Paths, p.DeviceIDs, p.Opt.DeviceID)
	if err != nil {
		return err
	}
	if err = checkDeviceIDs(p.Paths, ids); err != nil {
		return err
	}
	p.DeviceIDs = ids
	return nil
}

// DeviceIDAt returns the independently pinned hardware GUID, if available.
func (p *Request) DeviceIDAt(i int) string {
	if len(p.DeviceIDs) > 0 {
		return p.DeviceIDs[i]
	}
	return p.Opt.DeviceID
}

func (p *Request) optionsAt(i int) surface.Options {
	opt := p.Opt
	opt.Serial, opt.DeviceID = p.serial(i), p.DeviceIDAt(i)
	return opt
}

func (p *Request) serial(i int) string {
	if len(p.Serials) > 0 {
		return p.Serials[i]
	}
	return p.Opt.Serial
}

func effectiveSerials(paths, serials []string, single string) ([]string, error) {
	if single == "" {
		return serials, nil
	}
	if len(paths) != 1 || !disk.IsDevicePath(paths[0]) || len(serials) != 0 && (len(serials) != 1 || serials[0] != single) {
		return nil, errors.New("批次计划中的设备序列号不一致")
	}
	return []string{single}, nil
}

func (p *Request) preflight() (*batchPlan, error) {
	p.Paths, p.Serials, p.DeviceIDs = slices.Clone(p.Paths), slices.Clone(p.Serials), slices.Clone(p.DeviceIDs)
	var old *batchPlan
	if p.ResumeBatch != "" {
		if p.Offline || p.Opt.ResumeFrom != "" {
			return nil, errors.New("整批续扫不能同时指定离线报告或单盘断点")
		}
		s, plan, err := openPlan(p.ResumeBatch)
		if err != nil {
			return nil, err
		}
		p.resume, old = s, plan
		if rel, e := filepath.Rel(s.dir, resolveParent(p.Root)); e == nil && (rel == "." || filepath.IsLocal(rel)) {
			return nil, errors.New("续扫输出必须位于原批次目录外")
		}
		if len(p.Paths) != len(plan.Paths) {
			return nil, errors.New("需逐一重新指定原批次的全部来源")
		}
		p.Prefix = plan.Prefix
		serial, id := p.Opt.Serial, p.Opt.DeviceID
		p.Opt = plan.Opt
		p.Opt.Serial, p.Opt.DeviceID = serial, id
	}
	serials, err := effectiveSerials(p.Paths, p.Serials, p.Opt.Serial)
	if err != nil {
		return nil, err
	}
	p.Serials = serials
	p.DeviceIDs, err = effectiveSerials(p.Paths, p.DeviceIDs, p.Opt.DeviceID)
	if err != nil {
		return nil, err
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	if p.Offline {
		return nil, nil
	}
	p.images = make([]imageStamp, len(p.Paths))
	if old != nil {
		for i, path := range p.Paths {
			var serial string
			if len(old.Serials) > 0 {
				serial = old.Serials[i]
			}
			var id string
			if len(old.DeviceIDs) > 0 {
				id = old.DeviceIDs[i]
			}
			if old.Paths[i] != path || serial != p.serial(i) || id != p.DeviceIDAt(i) || disk.IsDevicePath(path) && serial == "" && id == "" {
				return nil, fmt.Errorf("第 %d 项的来源、顺序或设备标识与原计划不一致", i+1)
			}
		}
		p.images = old.Images
		if err := p.resume.prepare(p, old); err != nil {
			return nil, err
		}
	} else {
		for i, path := range p.Paths {
			if !disk.IsDevicePath(path) {
				p.images[i] = stamp(path)
			}
		}
		if p.Opt.ResumeFrom != "" {
			p.resume = &resumeState{}
			if err := p.resume.prepareSingle(p); err != nil {
				return nil, err
			}
		}
	}
	plan := &batchPlan{Schema: planSchema, Paths: p.Paths, Prefix: p.Prefix, Serials: p.Serials, DeviceIDs: p.DeviceIDs, Images: p.images, Opt: p.Opt, Jobs: p.Jobs, PDF: p.PDF}
	// A checkpoint path supplied to an earlier run is provenance only. A later
	// batch may consume only its own local snapshots.
	plan.Opt.ResumeFrom = ""
	if p.resume != nil {
		plan.Carry = p.resume.steps
	}
	return plan, nil
}

func (p *Request) savePlan(plan *batchPlan, guard *surface.Directory) (string, error) {
	if plan == nil {
		return "", nil
	}
	if p.resume != nil {
		for i, step := range p.resume.steps {
			if step.snapshot == "" {
				continue
			}
			if err := guard.Check(); err != nil {
				return "", err
			}
			if err := p.resume.guard.Check(); err != nil {
				return "", err
			}
			r := p.resume.seed
			if r == nil {
				var err error
				if r, err = step.load(); err != nil {
					return "", err
				}
			}
			if err := saveSeed(seedDir(p.Root, i), r); err != nil {
				return "", err
			}
		}
	}
	digest, encoded, err := planDigest(plan)
	if err != nil {
		return "", err
	}
	err = surface.WriteAtomic(filepath.Join(p.Root, "plan.json"), func(w io.Writer) error { _, e := io.Copy(w, bytes.NewReader(encoded)); return e })
	return digest, err
}
