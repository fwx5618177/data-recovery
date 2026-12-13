// Package parallel 提供"多盘并行扫描"helper —— 取证 / NAS 用户常常有 4-8 块盘要扫，
// 串行半天。多 engine + goroutine 并行扫，结果合并到一个事件流。
//
// 不复用 GUI 的 App，也不依赖 Wails；纯 Go 接口给 CLI / 测试 / 第三方集成用。
package parallel

import (
	"context"
	"sync"

	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

// DiskJob 单盘扫描任务。
//
// v2.8.34 加 JSON tag —— DiskJob 也作为"parallel:diskStart"事件 payload，
// 前端读 job.drivePath / job.mode 之前都是 undefined。同时入参反序列化
// Go 默认是 case-insensitive 所以前端发 camelCase 也能工作（之前），但事件 emit
// 输出走严格匹配，必须有 tag。
type DiskJob struct {
	DrivePath string         `json:"drivePath"`
	Mode      types.ScanMode `json:"mode"`
}

// JobResult 单盘扫完的结果。
//
// v2.8.34 加 JSON tag —— 之前作为 parallel:allDone 事件 payload，前端读
// r.drivePath / r.result 全 undefined。`Err` 字段是 error 接口（不能序列化），
// 改用 ErrMessage 字符串 + json:"-" 让上层显式转。
type JobResult struct {
	DrivePath string            `json:"drivePath"`
	Result    *types.ScanResult `json:"result"`
	Err       error             `json:"-"`
}

// ScanCallback 多盘并行模式下的 progress + file events
type ScanCallback struct {
	OnDiskStart    func(DiskJob)
	OnDiskProgress func(DiskJob, types.ScanProgress)
	OnFileFound    func(DiskJob, *types.RecoveredFile)
	OnDiskDone     func(JobResult)
}

// ScanMultiple 把 jobs 列表里的盘并行扫，最多 maxParallel 个同时跑（默认 = len(jobs)）。
//
// 注意：每个并行 goroutine 用一个独立 Engine（engine 内部全局状态，不能共享）。
// 内存占用会乘以并行度 — 对扫 4 块盘 + 每盘 200MB MFT 缓存来说 < 1GB，可接受。
func ScanMultiple(ctx context.Context, jobs []DiskJob, maxParallel int, cb ScanCallback) []JobResult {
	if maxParallel <= 0 || maxParallel > len(jobs) {
		maxParallel = len(jobs)
	}
	results := make([]JobResult, len(jobs))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup

	for i, job := range jobs {
		sem <- struct{}{}
		if err := ctx.Err(); err != nil {
			<-sem
			results[i] = JobResult{DrivePath: job.DrivePath, Err: err}
			continue
		}
		wg.Go(func() {
			defer func() { <-sem }()
			defer func() {
				if cb.OnDiskDone != nil {
					cb.OnDiskDone(results[i])
				}
			}()
			if cb.OnDiskStart != nil {
				cb.OnDiskStart(job)
			}
			if err := ctx.Err(); err != nil {
				results[i] = JobResult{DrivePath: job.DrivePath, Err: err}
				return
			}
			engine := recovery.NewEngine()
			defer engine.Shutdown()

			// Register after the engine has installed its cancellation hook.
			// AfterFunc also fires if cancellation happened during device open.
			var stopWatcher func() bool
			watcherDone := make(chan struct{})
			scb := recovery.ScanCallbacks{
				OnRegistered: func() {
					stopWatcher = context.AfterFunc(ctx, func() {
						defer close(watcherDone)
						engine.Stop()
					})
				},
				OnProgress: func(p types.ScanProgress) {
					if cb.OnDiskProgress != nil {
						cb.OnDiskProgress(job, p)
					}
				},
				OnFileFound: func(f *types.RecoveredFile) {
					if cb.OnFileFound != nil {
						cb.OnFileFound(job, f)
					}
				},
			}

			res, err := engine.Scan(job.DrivePath, job.Mode, scb)
			if stopWatcher != nil && !stopWatcher() {
				<-watcherDone
			}
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			results[i] = JobResult{DrivePath: job.DrivePath, Result: res, Err: err}
		})
	}

	wg.Wait()
	return results
}
