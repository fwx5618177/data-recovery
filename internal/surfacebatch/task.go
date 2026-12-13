package surfacebatch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"data-recovery/internal/surface"
)

const taskSchema = "data-recovery.task/v1"

type TaskInfo struct {
	PlanSHA256 string         `json:"planSHA256,omitempty"`
	Items      []Item         `json:"items,omitempty"`
	Schema     string         `json:"schema"`
	ID         string         `json:"id"`
	Output     string         `json:"output"`
	Status     string         `json:"status"`
	Error      string         `json:"error,omitempty"`
	Requested  int            `json:"requested"`
	Started    time.Time      `json:"started"`
	Updated    time.Time      `json:"updated"`
	Progress   []TaskProgress `json:"progress,omitempty"`
}
type TaskProgress struct {
	ID      string `json:"id"`
	Pass    int    `json:"pass"`
	Status  string `json:"status"`
	Read    int64  `json:"readBytes"`
	Planned int64  `json:"plannedBytes"`
	Errors  int64  `json:"errorBlocks"`
}
type tracker struct {
	guard  *surface.Directory
	info   TaskInfo
	paused atomic.Bool
	stop   chan struct{}
	done   chan struct{}
	err    error
}

func NewTaskID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
func startTracking(ctx context.Context, dir string, count int, cancel context.CancelFunc, guard *surface.Directory, digest string) (*tracker, error) {
	id := os.Getenv("DR_SURFACE_JOB_ID")
	if id == "" {
		id = NewTaskID()
	}
	t := &tracker{guard: guard, info: TaskInfo{PlanSHA256: digest, Schema: taskSchema, ID: id, Output: dir, Status: "running", Requested: count, Started: time.Now()}, stop: make(chan struct{}), done: make(chan struct{})}
	if err := t.write(); err != nil {
		return nil, err
	}
	go func() {
		defer close(t.done)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-t.stop:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				if _, err := os.Lstat(filepath.Join(dir, ".cancel")); err == nil {
					cancel()
					return
				}
				_, err := os.Lstat(filepath.Join(dir, ".pause"))
				pause := err == nil
				if t.paused.Swap(pause) != pause || time.Since(t.info.Updated) > 2*time.Second {
					t.info.Status = "running"
					if pause {
						t.info.Status = "paused"
					}
					if t.err = t.write(); t.err != nil {
						cancel()
						return
					}
				}
			}
		}
	}()
	return t, nil
}
func (t *tracker) write() error {
	if err := t.guard.Check(); err != nil {
		return err
	}
	t.info.Updated = time.Now()
	return surface.SaveJSON(filepath.Join(t.info.Output, "task.json"), t.info)
}
func (t *tracker) ready(ctx context.Context) bool {
	for t.paused.Load() {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(150 * time.Millisecond):
		}
	}
	return ctx.Err() == nil
}
func (t *tracker) stopUpdates() error {
	close(t.stop)
	<-t.done
	return t.err
}

// A trailing directory component forces the OS to reject a FIFO in place of
// the batch directory before opening it. Do not clean away the final dot.
func openTaskRoot(dir string) (*os.Root, error) {
	if dir == "" {
		return nil, errors.New("缺少任务目录")
	}
	return os.OpenRoot(filepath.Clean(dir) + string(filepath.Separator) + ".")
}

func readTask(dir string, withProgress bool) (*TaskInfo, error) {
	root, err := openTaskRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readTaskInRoot(root, withProgress)
}

func readTaskInRoot(root *os.Root, withProgress bool) (*TaskInfo, error) {
	var info TaskInfo
	if err := decodeFile(root, "task.json", &info, 1<<20); err != nil {
		return nil, err
	}
	if info.Schema != taskSchema || info.Requested < 1 || info.Requested > 1024 || info.ID == "" || len(info.Items)+len(info.Progress) != 0 {
		return nil, errors.New("任务元数据无效")
	}
	if (info.Status == "running" || info.Status == "paused") && time.Since(info.Updated) > 20*time.Second {
		info.Status = "stale"
	}
	if withProgress {
		var batch Batch
		if err := decodeFile(root, "index.json", &batch, maxIndexBytes); err == nil {
			if err := validateTaskIndex(&info, &batch); err != nil {
				return nil, err
			}
			info.Items = batch.Items
		} else if !os.IsNotExist(err) || info.Status == "complete" {
			return nil, fmt.Errorf("批次索引不可用: %w", err)
		}
		for i := 1; i <= info.Requested; i++ {
			var p TaskProgress
			if err := decodeFile(root, fmt.Sprintf("%03d/progress.json", i), &p, 1<<20); err == nil {
				info.Progress = append(info.Progress, p)
			} else if !os.IsNotExist(err) {
				return nil, fmt.Errorf("第 %d 项进度不可用: %w", i, err)
			}
		}
	}
	return &info, nil
}

func Control(action, dir string) (any, error) {
	if action == "task-list" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		tasks := []*TaskInfo{}
		for _, e := range entries {
			if e.IsDir() {
				if t, err := readTask(filepath.Join(dir, e.Name()), false); err == nil {
					tasks = append(tasks, t)
				}
			}
		}
		return tasks, nil
	}
	switch action {
	case "task-status", "task-pause", "task-resume", "task-cancel":
	default:
		return nil, errors.New("无效的任务操作")
	}
	root, err := openTaskRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := readTaskInRoot(root, action == "task-status")
	if err != nil || action == "task-status" {
		return info, err
	}
	return requestControl(root, action, info)
}

func requestControl(root *os.Root, action string, info *TaskInfo) (any, error) {
	if info.Status != "running" && info.Status != "paused" {
		return nil, errors.New("任务进程不在运行，请检查断点")
	}
	name := ".pause"
	if action == "task-cancel" {
		name = ".cancel"
	}
	var err error
	if action == "task-resume" {
		if fi, e := root.Lstat(name); e == nil {
			if !fi.Mode().IsRegular() || fi.Size() != 0 {
				return nil, errors.New("暂停标记无效")
			}
			err = root.Remove(name)
		} else if !os.IsNotExist(e) {
			err = e
		}
	} else {
		f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e == nil {
			err = f.Close()
		} else if !os.IsExist(e) {
			err = e
		} else if fi, e := root.Lstat(name); e != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
			return nil, errors.New("任务控制标记无效")
		}
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": info.ID, "requested": action, "status": "accepted"}, nil
}

func Status(dir string) (*TaskInfo, error) { return readTask(dir, true) }

// Larger jobs can exceed 1 MiB with many serial numbers and detailed grades.
// Progress snapshots and the task header retain their separate 1 MiB limit.
const maxIndexBytes = 16 << 20

// A pre-open Lstat does not control the file eventually opened. In particular,
// a FIFO must be opened nonblocking and rejected before the first read.
func openRecord(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	f, err := root.OpenFile(name, recordReadFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, fmt.Errorf("%s 已变化或不是普通文件", name)
	}
	return f, info, nil
}

func decodeFile(root *os.Root, name string, v any, limit int64) error {
	fi, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() > limit {
		return fmt.Errorf("%s 必须是大小不超过 %d 字节的普通文件", name, limit)
	}
	f, current, err := openRecord(root, name)
	if err != nil {
		return err
	}
	defer f.Close()
	if current.Size() > limit {
		return fmt.Errorf("%s 在打开时大小已改变", name)
	}
	if !os.SameFile(fi, current) {
		// Heartbeats and indexes use atomic replacement. Accept the opened
		// version only if it now matches a regular non-link at the same name.
		latest, err := root.Lstat(name)
		if err != nil || !latest.Mode().IsRegular() || latest.Size() > limit || !os.SameFile(current, latest) {
			return fmt.Errorf("%s 在读取时被替换", name)
		}
	}
	reader := &io.LimitedReader{R: f, N: limit + 1}
	dec := json.NewDecoder(reader)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("无法解析 %s: %w", name, err)
	}
	if dec.Decode(new(any)) != io.EOF || reader.N <= 0 {
		return fmt.Errorf("%s 超长或包含无效尾部", name)
	}
	return nil
}
