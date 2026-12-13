package appcore

import (
	"context"
	"fmt"
	"sync"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"data-recovery/internal/disk"
	"data-recovery/internal/parallel"
	"data-recovery/internal/types"
)

// ============================================================
// 扫描
// ============================================================

// StartScan 开始扫描指定驱动器
// drivePath: 驱动器路径（如 \\.\PhysicalDrive0）
// mode: 扫描模式（quick / deep / full），为空时默认使用 full
func (a *App) StartScan(drivePath string, mode string) error {
	return a.startScanInternal(drivePath, mode, false)
}

// StartScanWithOptions 启动扫描，支持取证模式开关。
//
// includeDeletedPartitions=true 会在 NTFS / exFAT / FAT 上启用全盘 brute-force 扫描
// 找已删除/丢失的分区。代价：每个支持的 FS 多读一遍全盘 IO（125GB U 盘 ≈ 多 1-2 小时）。
// 使用场景：被盗笔记本被重装系统后救回原数据 / 司法取证 / R-Studio "Deleted partition recovery" 同款流程。
//
// 健康盘走默认 StartScan 即可，速度快得多。
func (a *App) StartScanWithOptions(drivePath string, mode string, includeDeletedPartitions bool) error {
	return a.startScanInternal(drivePath, mode, includeDeletedPartitions)
}

// GetScanResults 获取当前扫描结果
func (a *App) GetScanResults() *types.ScanResult {
	return a.engine.Results()
}

// ReadFilePreview 读取指定 fileID 在源盘上的前 maxBytes 字节，供前端做图片预览。
// 返回的 []byte 在 Wails JSON 传输层会自动被 base64 编码为字符串。
// 建议仅对 category=image 的文件调用，调用者自行根据扩展名拼 data URL。
func (a *App) ReadFilePreview(fileID string, maxBytes int) ([]byte, error) {
	if fileID == "" {
		return nil, fmt.Errorf("文件 ID 为空")
	}
	return a.engine.ReadFilePreview(fileID, maxBytes)
}

// ParallelScanDrives 多盘并行扫描（**同步阻塞**版，CLI / 测试用）。
//
// 前端不要直接用这个 —— 它在 wails IPC 上会卡住 UI 线程几分钟到几小时。
// 前端走 StartParallelScanDrives 异步版。
//
// jobs 里每项是 {drivePath, mode}；最多 maxParallel 个同时跑。
// 进度通过 parallel:diskStart / parallel:diskProgress / parallel:fileFound / parallel:diskDone 事件流推送。
func (a *App) ParallelScanDrives(jobs []parallel.DiskJob, maxParallel int) []parallel.JobResult {
	ctx, release, err := a.reserveParallelScan()
	if err != nil {
		out := make([]parallel.JobResult, len(jobs))
		for i, job := range jobs {
			out[i] = parallel.JobResult{DrivePath: job.DrivePath, Err: err}
		}
		return out
	}
	defer release()
	cb := parallel.ScanCallback{
		OnDiskStart: func(j parallel.DiskJob) {
			wailsRuntime.EventsEmit(a.ctx, "parallel:diskStart", j)
		},
		OnDiskProgress: func(j parallel.DiskJob, p types.ScanProgress) {
			wailsRuntime.EventsEmit(a.ctx, "parallel:diskProgress", map[string]any{
				"drive": j.DrivePath, "progress": p,
			})
		},
		OnFileFound: func(j parallel.DiskJob, f *types.RecoveredFile) {
			wailsRuntime.EventsEmit(a.ctx, "parallel:fileFound", map[string]any{
				"drive": j.DrivePath, "file": f,
			})
		},
		OnDiskDone: func(res parallel.JobResult) {
			wailsRuntime.EventsEmit(a.ctx, "parallel:diskDone", res)
		},
	}
	return parallel.ScanMultiple(ctx, jobs, maxParallel, cb)
}

func (a *App) reserveParallelScan() (context.Context, func(), error) {
	a.parallelMu.Lock()
	defer a.parallelMu.Unlock()
	a.mu.Lock()
	active := a.installing || a.surfaceTask.active() || a.wishState.running != nil
	a.mu.Unlock()
	if active {
		return nil, nil, fmt.Errorf("扫盘或存储助手任务进行中，请先停止")
	}
	a.stopParallelLocked()
	ctx, cancel := context.WithCancel(a.ctx)
	done := make(chan struct{})
	a.parallelCancel, a.parallelDone = cancel, done
	return ctx, func() {
		cancel()
		close(done)
	}, nil
}

// StartParallelScanDrives 给 GUI 用的"启动多盘并行扫描"异步入口（v2.8.5）。
//
// 立刻返回 nil；扫描在后台 goroutine 跑，进度通过事件流推前端：
//   - "parallel:diskStart"    {drivePath, mode}
//   - "parallel:diskProgress" {drive, progress: ScanProgress}
//   - "parallel:fileFound"    {drive, file}
//   - "parallel:diskDone"     {drivePath, result, err}
//   - "parallel:allDone"      {results: []JobResult}   ← 新增，所有盘扫完
//
// 同时只允许一个 multi-disk 任务在跑：再调一次会先 cancel 旧的。
func (a *App) StartParallelScanDrives(jobs []parallel.DiskJob, maxParallel int) error {
	if len(jobs) == 0 {
		return fmt.Errorf("没有要扫描的盘")
	}
	if maxParallel <= 0 {
		maxParallel = 1
	}

	ctx, release, err := a.reserveParallelScan()
	if err != nil {
		return err
	}

	go func() {
		defer release()
		emit := func(name string, payload any) {
			if ctx.Err() == nil {
				a.emitEvent(name, payload)
			}
		}

		// v2.8.38 perf: 给 parallel:fileFound 加 per-disk 节流 + 批量 emit。
		//
		// 之前每个文件命中都 emit 一次（10 万文件 = 10 万次 IPC），并且 payload
		// 里塞整个 RecoveredFile 结构 —— 但前端 OnFileFound 只是 filesFound++
		// 计数，**完全不读 file 字段**。纯浪费带宽。
		//
		// 新策略：
		//   - 每盘维护待发 delta + lastEmit；每 100ms OR 累计 50 文件触发一次 emit
		//   - payload 改为 {drive, delta}（小 int），不再塞 RecoveredFile 结构
		//   - OnDiskDone 时刷一次剩余 delta；如果还没出过 diskDone 兜底有 diskProgress
		//     携带 progress.filesFound
		//
		// 前端配合：FileFound handler 读 p.delta 累加（旧版 +1，新版 +delta）。
		type fileBatch struct {
			delta    int
			lastEmit time.Time
		}
		var batchMu sync.Mutex
		batches := make(map[string]*fileBatch)
		flushFileBatch := func(drive string, force bool) {
			batchMu.Lock()
			b, ok := batches[drive]
			if !ok {
				batchMu.Unlock()
				return
			}
			if !force && b.delta < 50 && time.Since(b.lastEmit) < 100*time.Millisecond {
				batchMu.Unlock()
				return
			}
			delta := b.delta
			b.delta = 0
			b.lastEmit = time.Now()
			batchMu.Unlock()
			if delta > 0 {
				emit("parallel:fileFound", map[string]any{
					"drive": drive,
					"delta": delta,
				})
			}
		}

		cb := parallel.ScanCallback{
			OnDiskStart: func(j parallel.DiskJob) {
				batchMu.Lock()
				batches[j.DrivePath] = &fileBatch{lastEmit: time.Now()}
				batchMu.Unlock()
				emit("parallel:diskStart", j)
			},
			OnDiskProgress: func(j parallel.DiskJob, p types.ScanProgress) {
				emit("parallel:diskProgress", map[string]any{
					"drive": j.DrivePath, "progress": p,
				})
			},
			OnFileFound: func(j parallel.DiskJob, f *types.RecoveredFile) {
				batchMu.Lock()
				b, ok := batches[j.DrivePath]
				if !ok {
					b = &fileBatch{lastEmit: time.Now()}
					batches[j.DrivePath] = b
				}
				b.delta++
				batchMu.Unlock()
				flushFileBatch(j.DrivePath, false)
			},
			OnDiskDone: func(res parallel.JobResult) {
				flushFileBatch(res.DrivePath, true) // 收尾必发剩余 delta
				// 序列化 err 让前端能拿到字符串
				payload := map[string]any{
					"drivePath": res.DrivePath,
					"result":    res.Result,
				}
				if res.Err != nil {
					payload["error"] = res.Err.Error()
				}
				emit("parallel:diskDone", payload)
			},
		}
		results := parallel.ScanMultiple(ctx, jobs, maxParallel, cb)
		// 序列化所有结果并发 allDone
		serialized := make([]map[string]any, 0, len(results))
		for _, r := range results {
			item := map[string]any{
				"drivePath": r.DrivePath,
				"result":    r.Result,
			}
			if r.Err != nil {
				item["error"] = r.Err.Error()
			}
			serialized = append(serialized, item)
		}
		emit("parallel:allDone", serialized)
	}()
	return nil
}

// CancelParallelScan 让正在跑的 StartParallelScanDrives 立刻退出（用户关 modal / 点取消）
func (a *App) CancelParallelScan() {
	a.parallelMu.Lock()
	defer a.parallelMu.Unlock()
	a.stopParallelLocked()
}

func (a *App) stopParallelLocked() {
	if a.parallelCancel != nil {
		a.parallelCancel()
		<-a.parallelDone
		a.parallelCancel, a.parallelDone = nil, nil
	}
}

// GetBadSectors 返回最近一次扫描中 ResilientReader 跳过的坏扇区列表。
// Engine.Scan 现在自动包 ResilientReader → 用户不用管；前端可直接展示。
func (a *App) GetBadSectors() []disk.BadSector {
	if bs := a.engine.BadSectors(); bs != nil {
		return bs
	}
	return []disk.BadSector{}
}

// EncryptedReaderCacheStatsResp 给前端的统一返回（即便没缓存也带 Active 字段）
type EncryptedReaderCacheStatsResp struct {
	Active bool            `json:"active"` // false = 当前扫描非加密卷或无缓存
	Stats  disk.CacheStats `json:"stats"`
}

// GetEncryptedReaderCacheStats 返回加密卷扫描的 sector 缓存命中率快照。
//
// 给 UI 显示"BitLocker / LUKS / VeraCrypt 卷扫描缓存命中率 87%"，让用户
// 直观看到优化生效。Active=false 时表示当前扫描不是加密卷链路，前端应隐藏该面板。
//
// 数据是 Engine 实时维护的，扫描中可定期 poll 看变化。
func (a *App) GetEncryptedReaderCacheStats() EncryptedReaderCacheStatsResp {
	stats, ok := a.engine.EncryptedReaderCacheStats()
	return EncryptedReaderCacheStatsResp{Active: ok, Stats: stats}
}
