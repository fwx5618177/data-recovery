package surfacebatch

import (
	"context"
	"errors"
	"time"
)

// Wait polls the small task header through one directory handle. A client that
// stops waiting must not cancel the detached worker. Paused/stale tasks need
// operator attention and are returned immediately, as are terminal states.
func Wait(ctx context.Context, dir, id string) (*TaskInfo, error) {
	if id == "" {
		return nil, errors.New("请传入启动时返回的任务 ID")
	}
	root, err := openTaskRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var plan, output string
	var count int
	delay := 100 * time.Millisecond
	for {
		header, e := readTaskInRoot(root, false)
		if e != nil {
			return nil, e
		}
		if count == 0 {
			plan, count, output = header.PlanSHA256, header.Requested, header.Output
		}
		if header.ID != id || header.PlanSHA256 != plan || header.Requested != count || header.Output != output {
			return nil, errors.New("任务 ID 或批次计划已变化，停止等待")
		}
		if header.Status != "running" || ctx.Err() != nil {
			task, e := readTaskInRoot(root, true)
			if e != nil {
				return nil, e
			}
			if task.ID != id || task.PlanSHA256 != plan || task.Requested != count || task.Output != output {
				return nil, errors.New("获取结果时任务发生变化")
			}
			switch task.Status {
			case "complete", "paused", "failed", "stale", "cancelled":
			case "running":
				if ctx.Err() == nil {
					continue
				}
				return task, ctx.Err()
			default:
				return nil, errors.New("任务状态无效")
			}
			return task, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(delay):
			delay = min(time.Second, delay*2)
		}
	}
}
