package surfacebatch

import (
	"errors"
	"os"
	"path/filepath"

	"data-recovery/internal/disk"
)

// Control applies a marker to a live task in an authorized report root. A
// session can reattach after restarting, but every source of that task must
// still be covered by the operator's grants. The report itself grants nothing.
func (a *Authorization) Control(action, dir string) (any, error) {
	switch action {
	case "task-pause", "task-resume", "task-cancel":
	default:
		return nil, errors.New("无效的任务控制操作")
	}
	name := filepath.Base(dir)
	if len(a.Sources) == 0 || name == "." || !filepath.IsLocal(name) || filepath.Join(a.Root.Path, name) != dir || a.CheckRoot() != nil {
		return nil, errors.New("任务目录或来源未授权")
	}
	parent, err := openTaskRoot(a.Root.Path)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	f, err := parent.Open(".")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rootInfo, err := f.Stat()
	if err != nil || openedIdentity(f, rootInfo) != a.Root.Stamp.ID {
		return nil, errors.New("报告根目录已更换")
	}
	fi, err := parent.Lstat(name)
	if err != nil || !fi.IsDir() {
		return nil, errors.New("需要原始任务目录")
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(fi, opened) {
		return nil, errors.New("任务目录已更换")
	}
	info, err := readTaskInRoot(root, false)
	if err != nil || info.Output != dir || (info.Status != "running" && info.Status != "paused") {
		return nil, errors.New("需要原目录内的活动任务")
	}
	var plan batchPlan
	if err = decodeFile(root, "plan.json", &plan, maxIndexBytes); err != nil || !a.permitsTask(info, &plan, action) {
		return nil, errors.New("任务计划损坏或来源与授权不匹配")
	}
	lock, err := root.Lstat(".surface.lock")
	if err != nil || !lock.Mode().IsRegular() || lock.Size() != 0 {
		return nil, errors.New("缺少有效的任务锁")
	}
	// A copied or interrupted task can still have a fresh heartbeat. Check
	// contention on the opened file. A permissions error proves nothing.
	claim, observed, err := openRecord(root, ".surface.lock")
	if err != nil {
		return nil, err
	}
	defer claim.Close()
	if !os.SameFile(lock, observed) || !taskLockHeld(claim) {
		return nil, errors.New("任务进程不在运行")
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(current, opened) || a.CheckRoot() != nil {
		return nil, errors.New("任务目录已更换")
	}
	return requestControl(root, action, info)
}

func (a *Authorization) permitsTask(info *TaskInfo, plan *batchPlan, action string) bool {
	n := len(plan.Paths)
	digest, _, err := planDigest(plan)
	if err != nil || digest != info.PlanSHA256 || plan.Schema != planSchema || n != info.Requested ||
		n > len(a.Sources) || len(plan.Images) != n || len(plan.Carry) != 0 && len(plan.Carry) != n || plan.Opt.Validate() != nil {
		return false
	}
	serials, err := effectiveSerials(plan.Paths, plan.Serials, plan.Opt.Serial)
	if err != nil || len(serials) != 0 && len(serials) != n {
		return false
	}
	grants := make(map[string]Grant, len(a.Sources))
	for _, grant := range a.Sources {
		grants[grant.Path] = grant
	}
	for i, path := range plan.Paths {
		g, ok := grants[path]
		if !ok {
			return false
		}
		delete(grants, path)
		switch {
		case disk.IsDevicePath(path):
			if g.Offline || !plan.Opt.RequireSmart || len(serials) != n || !disk.ValidSerial(serials[i]) {
				return false
			}
		case g.Offline:
			if _, e := os.Lstat(path); !os.IsNotExist(e) || len(plan.Carry) != n || plan.Carry[i].Action != "reused" {
				return false
			}
		default:
			image := plan.Images[i]
			if g.Stamp.ID == "" || image.ID != g.Stamp.ID || image.Size != g.Stamp.Size || image.Modified != g.Stamp.Modified {
				return false
			}
			// Keep pause and cancellation available if an operator removed a live source.
			if action == "task-resume" && !g.Stamp.matches(path) {
				if _, e := os.Lstat(path); !os.IsNotExist(e) || len(plan.Carry) != n || plan.Carry[i].Action != "reused" {
					return false
				}
			}
		}
	}
	return true
}
