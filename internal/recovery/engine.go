package recovery

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"data-recovery/internal/carver"
	"data-recovery/internal/disk"
	"data-recovery/internal/exfat"
	"data-recovery/internal/ext4"
	"data-recovery/internal/fat"
	"data-recovery/internal/logging"
	"data-recovery/internal/ntfs"
	"data-recovery/internal/signature"
	"data-recovery/internal/types"
	"data-recovery/internal/validator"
)

// logger 为本包的结构化 logger，所有日志统一加 component=engine 便于过滤。
var logger = logging.L().With("component", "engine")

// ScanCallbacks 扫描回调函数集合
type ScanCallbacks struct {
	// Called once after the engine has reserved its source and installed Stop.
	OnRegistered func()
	OnProgress   func(types.ScanProgress)
	OnFileFound  func(*types.RecoveredFile)
	// Optional callback on the open source before registration. Returning an
	// error preserves the previous results, e.g. when a device was replaced.
	OnSourceFingerprint func(string, error) error
	// Only prepared after checking the saved source fingerprint.
	resumeFiles  []*types.RecoveredFile
	resumeOffset int64
}

// RecoverCallbacks 恢复回调函数集合
type RecoverCallbacks struct {
	OnProgress func(types.RecoveryProgress)
}

// FileRecoveryState 单个文件的恢复最终状态。
type FileRecoveryState string

const (
	RecoveryStateSuccess FileRecoveryState = "success"
	RecoveryStateFailed  FileRecoveryState = "failed"
	RecoveryStatePartial FileRecoveryState = "partial"
	RecoveryStateSkipped FileRecoveryState = "skipped"
)

// FileRecoveryRecord 记录一次恢复操作中单个文件的落地情况，
// 用于前端展示失败清单和"只重试失败文件"功能。
type FileRecoveryRecord struct {
	FileID      string            `json:"fileId"`
	FileName    string            `json:"fileName"`
	Category    string            `json:"category"`
	Size        int64             `json:"size"`
	SizeHuman   string            `json:"sizeHuman"`
	State       FileRecoveryState `json:"state"`
	OutputPath  string            `json:"outputPath,omitempty"`
	SHA256      string            `json:"sha256,omitempty"`
	Message     string            `json:"message,omitempty"`
	DurationMs  int64             `json:"durationMs"`
	CompletedAt time.Time         `json:"completedAt"`
}

// RecoveryResult 恢复操作的结果汇总。
type RecoveryResult struct {
	// ManifestSHA256 binds CLI retries to the exact bytes encoded by the engine.
	ManifestSHA256 string                `json:"-"`
	ManifestPath   string                `json:"manifestPath,omitempty"`
	Succeeded      int                   `json:"success"`       // 完整恢复 + validator 判 valid
	LowConfidence  int                   `json:"lowConfidence"` // 走 _low_confidence/ 子目录（validator 判不完全可靠）
	Partial        int                   `json:"partial"`       // 大小不完整恢复
	Failed         int                   `json:"failed"`        // 写盘失败 / 读源盘出错
	Skipped        int                   `json:"skipped"`       // validator 判 invalid → 拒绝交付
	Duplicates     int                   `json:"duplicates"`    // 跨源 SHA-256 去重数量
	Total          int                   `json:"total"`
	Records        []*FileRecoveryRecord `json:"records"`
}

type ntfsRecoverySource struct {
	Entry           *ntfs.MFTEntry
	Boot            *ntfs.BootSector
	PartitionOffset int64
}

// exfatRecoverySource 保存 exFAT 文件恢复所需的一切：
// 起始簇 / 分区偏移 / boot sector（算 cluster→byte 要）。
type exfatRecoverySource struct {
	Entry           exfat.DirEntry
	Boot            *exfat.BootSector
	PartitionOffset int64
}

// fatRecoverySource 保存 FAT12/16/32 文件恢复所需
type fatRecoverySource struct {
	Entry           fat.DirEntry
	Boot            *fat.BootSector
	PartitionOffset int64
}

// extRecoverySource 保存 ext2/3/4 文件恢复所需 —— inode + 超块 + 块组描述符
type extRecoverySource struct {
	Inode      *ext4.Inode
	SuperBlock *ext4.SuperBlock
	GroupDescs []ext4.GroupDesc
}

// Engine 恢复引擎 — 整个系统的顶层协调器
type Engine struct {
	mu sync.RWMutex

	sigDB        *signature.SignatureDB
	reader       disk.DiskReader
	carverEng    *carver.Engine
	ntfsScn      *ntfs.Scanner
	valid        *validator.Validator
	closed       bool
	previewCount int
	activeReads  sync.WaitGroup

	// NTFS 扫描缓存，用于恢复阶段
	ntfsSources map[string]ntfsRecoverySource

	// exFAT 扫描缓存，用于恢复阶段
	exfatSources map[string]exfatRecoverySource

	// FAT12/16/32 扫描缓存，用于恢复阶段
	fatSources map[string]fatRecoverySource

	// ext2/3/4 扫描缓存
	extSources map[string]extRecoverySource

	// APFS 扫描缓存（每个文件按 extent 列表恢复）
	apfsSources map[string]apfsRecoverySource

	// FileVault VEK：volume UUID → VEK 字节，用户 unlock 后注入让 FileVault 卷也能枚举
	apfsVEKs map[[16]byte][]byte

	// HFS+ 扫描缓存（每个文件按 fork extents 恢复）
	hfsplusSources map[string]hfsplusRecoverySource

	// Btrfs 扫描缓存（每个文件按 extent 列表 + chunk catalog 恢复）
	btrfsSources map[string]btrfsRecoverySource

	// 加密卷 reader 的 sector cache 引用（如果当前扫描走加密卷链路）。
	// ScanWithReader 时通过类型断言填充；EncryptedReaderCacheStats() 给前端
	// 取实时命中率展示。
	cacheStatsReader cacheStatsProvider

	results    []*types.RecoveredFile
	scanning   bool
	recovering bool

	// 最近一次恢复操作的每文件结果，供前端展示失败清单和执行重试
	lastRecovery []*FileRecoveryRecord

	scanCancel    context.CancelFunc
	recoverCancel context.CancelFunc

	// scanDone 是当前扫描的"真正退出"信号。v2.8.24 加 —— 结构性修复：
	// 之前 Engine.Stop 只 poll e.scanning flag 10s 超时返回，把"扫描已停"假象
	// 报给前端但 goroutine 还活着持续读盘。现在 ScanWithReaderOptions 启动时
	// 创建这个 channel，defer 时 close 之；Stop 同步等它 close。无 timeout —
	// 卡死时宁可 IPC 挂起让用户看到"停止中..."，也不能撒谎说"已停"实际还在读。
	//
	// 为 nil 时表示当前没有扫描在跑（初始 / 上次 Done 后未清）。
	scanDone chan struct{}

	// resilientReader 当前扫描会话用的带坏块保护的 reader（由 Scan 自动包装）
	// 用来在扫完后汇报 BadSectors 给前端"坏扇区清单"UI
	resilientReader *disk.ResilientReader

	// 本次扫描的 carver 起点（0 = 全盘扫，>0 = 断点续扫）
	// persistLoop 靠 CurrentCarverOffset() 拉当前 carver 位置写 session
	carverStartOffset int64

	// 下次 Scan 启动时 carver 起点，消费一次即清零（SetResumeCarverOffset 设置）
	// 避免重复使用同一个 resume 点
	nextResumeCarverOffset int64

	// NAS 会话池：Batch 2 新增的 SMB/NFS 扫描持有的远端会话
	// Shutdown 时统一 Close；Recover 阶段按 nasSources[id] 查 session 拷文件
	nasSMBSessions []*netfsSMBSession // type alias：见 nas_scan.go 的 import
	nasNFSSessions []*netfsNFSSession
	nasSources     map[string]NASRecoverySource

	// iOS 备份会话池（Batch 3）：一次扫描对应一个 *ios.Session；Shutdown 时 Close（删临时明文 Manifest.db）
	iosSessions []*iosSessionAlias
	iosSources  map[string]iosRecoverySource

	// Android `.ab` 备份池（Batch 4）。Backup 不持有 fd（每次 reopen），但持有 master key 内存
	// Shutdown 时清密钥
	androidBackups []*androidBackupAlias
	androidSources map[string]androidRecoverySource

	// localSourceDir v2.8.54: ADB pull / 用户拖入目录等"已经在本地"的扫描来源根目录。
	// 跟 reader / iosSessions / androidBackups 互斥（最多设一个）。
	// 给 ValidateRecoveryTarget 用 —— 拿这个跟 outputDir 做跨盘校验，避免输出盘
	// 跟源在同一物理盘。
	localSourceDir string
	localFiles     map[string]os.FileInfo
}

// NewEngine 创建新的恢复引擎实例
func NewEngine() *Engine {
	return &Engine{
		sigDB: signature.NewSignatureDB(),
	}
}

// SetAPFSVEK 注入 FileVault 卷的 VEK；volumeUUID 是 apfs_superblock.uuid（大端 GUID 字节）。
// 调用时机：用户在 UI 输入密码后、App 用 keybag 解出 VEK → 调这个方法把 VEK 挂到 engine，
// 随后 engine 的 APFS scan 路径自动对该 UUID 卷启用 EncryptedReader。
func (e *Engine) SetAPFSVEK(volumeUUID [16]byte, vek []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.apfsVEKs == nil {
		e.apfsVEKs = make(map[[16]byte][]byte)
	}
	e.apfsVEKs[volumeUUID] = append([]byte(nil), vek...)
}

func (e *Engine) getAPFSVEK(volumeUUID [16]byte) []byte {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.apfsVEKs[volumeUUID]
}

// IsScanning 返回当前是否正在扫描
func (e *Engine) IsScanning() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.scanning
}

// phaseBudget 各阶段在总进度条上的起止百分比。
//
// 为什么需要双套预算：默认模式（fast path only）下 FS scan 是毫秒级，carver 是真实 IO 大头；
// 取证模式（brute-force on）下 ntfs/exfat/fat 各跑一遍全盘 IO，预算需要让 brute-force 阶段
// 占大部分。v2.8.7 之前用单套预算（FAT 只占 0.5%）→ 用户看到 14% 卡死十几小时。
type phaseBudget struct {
	ntfsStart, ntfsEnd         float64
	exfatStart, exfatEnd       float64
	fatStart, fatEnd           float64
	extStart, extEnd           float64
	apfsStart, apfsEnd         float64
	hfsplusStart, hfsplusEnd   float64
	btrfsStart, btrfsEnd       float64
	carverStart, carverEnd     float64
	validateStart, validateEnd float64
}

// fastBudget：默认模式（不做 brute-force）。FS scan 都是毫秒级，carver 占 86% 的进度条
// 因为它确实占 ~95% 的实际耗时。
var fastBudget = phaseBudget{
	ntfsStart: 0, ntfsEnd: 2,
	exfatStart: 2, exfatEnd: 4,
	fatStart: 4, fatEnd: 5,
	extStart: 5, extEnd: 6,
	apfsStart: 6, apfsEnd: 7,
	hfsplusStart: 7, hfsplusEnd: 8,
	btrfsStart: 8, btrfsEnd: 9,
	carverStart: 9, carverEnd: 95,
	validateStart: 95, validateEnd: 100,
}

// forensicBudget：取证模式（IncludeDeletedPartitions=true）。
// ntfs/exfat/fat 各做一遍全盘 brute-force IO + carver 第四遍全盘 IO，所以四块平均分预算。
var forensicBudget = phaseBudget{
	ntfsStart: 0, ntfsEnd: 25,
	exfatStart: 25, exfatEnd: 50,
	fatStart: 50, fatEnd: 70,
	extStart: 70, extEnd: 72,
	apfsStart: 72, apfsEnd: 74,
	hfsplusStart: 74, hfsplusEnd: 76,
	btrfsStart: 76, btrfsEnd: 78,
	carverStart: 78, carverEnd: 95,
	validateStart: 95, validateEnd: 100,
}

// Scan 主扫描方法，根据扫描模式协调各子模块完成磁盘扫描
//
// 参数:
//   - drivePath:  磁盘设备路径
//   - mode:       扫描模式 (quick/deep/full)
//   - callbacks:  扫描回调函数集合
//
// 默认 IncludeDeletedPartitions=false（行业标准 Quick scan 行为）。
// 想要 forensic 模式找已删除分区的 caller 用 ScanWithOptions / ScanWithReaderOptions。
//
// 返回扫描结果汇总和可能的错误
func (e *Engine) Scan(
	drivePath string,
	mode types.ScanMode,
	callbacks ScanCallbacks,
) (*types.ScanResult, error) {
	return e.ScanWithOptions(drivePath, types.ScanOptions{Mode: mode}, callbacks)
}

// ScanWithOptions 是 Scan 的完整版，支持 ScanOptions 细粒度控制（比如 forensic 模式）。
func (e *Engine) ScanWithOptions(
	drivePath string,
	opts types.ScanOptions,
	callbacks ScanCallbacks,
) (*types.ScanResult, error) {
	base := disk.NewReader(drivePath)
	if err := disk.OpenWithTimeout(base, 5*time.Second); err != nil {
		return nil, fmt.Errorf("打开磁盘设备失败: %w", err)
	}
	// 包两层保护：
	//   1. TimeoutReader: 单次 ReadAt 超时 8s → 把 driver 层 hang 当坏块
	//   2. ResilientReader: 遇坏块按扇区切分重试 2 次，仍失败就 0 填充 + 记录
	// 链路：Engine → ResilientReader → TimeoutReader → 平台 reader
	reader := disk.NewTimeoutReader(base, 0)
	defer func() {
		if err := base.Close(); err != nil {
			logger.Warn("关闭磁盘设备失败", "err", err)
		}
	}()
	return e.ScanWithReaderOptions(disk.NewResilientReader(reader, int64(base.SectorSize()), 0), opts, callbacks)
}

// ScanWithReader 与 Scan 相同，但 DiskReader 由调用方提供（已打开）。
//
// 给"需要在原始磁盘之上再套一层"的场景用，典型的是 BitLocker：
//
//	物理盘 → bitlocker.DecryptingReader（透明解密）→ ScanWithReader
//
// 调用方负责 reader 的生命周期（Open/Close 都由调用方掌控）。
//
// 默认 IncludeDeletedPartitions=false（同 Scan）。Forensic 模式用 ScanWithReaderOptions。
func (e *Engine) ScanWithReader(
	reader disk.DiskReader,
	mode types.ScanMode,
	callbacks ScanCallbacks,
) (*types.ScanResult, error) {
	return e.ScanWithReaderOptions(reader, types.ScanOptions{Mode: mode}, callbacks)
}

// ScanWithReaderOptions 是 ScanWithReader 的完整版，支持 ScanOptions。
func (e *Engine) ScanWithReaderOptions(
	reader disk.DiskReader,
	opts types.ScanOptions,
	callbacks ScanCallbacks,
) (*types.ScanResult, error) {
	mode := opts.Mode
	if reader == nil {
		return nil, fmt.Errorf("reader 不能为 nil")
	}
	// v2.8.28: 前端"多盘并行扫描"对话框默认 mode="auto"（"自动（推荐）"），但
	// switch case 只认 quick/deep/full —— 用户报"未知扫描模式: auto"。
	// "auto" / "" / "default" 都规范成 full（业界默认值，所有 FS 全跑 + 深度雕刻）。
	switch string(mode) {
	case "", "auto", "default":
		mode = types.ScanFull
	}

	// Capture identity even without a checkpoint store. Sampling uses the
	// original backing handle, before any zero fill by the resilient reader.
	registered := reader
	identity := disk.IdentityReader(reader)
	if identity == nil && callbacks.OnSourceFingerprint != nil {
		identity = reader
	}
	if identity != nil {
		fp, err := fingerprint(identity)
		if callbacks.OnSourceFingerprint != nil {
			if callbackErr := callbacks.OnSourceFingerprint(fp, err); callbackErr != nil {
				return nil, callbackErr
			}
		}
		if err != nil {
			return nil, fmt.Errorf("无法核实扫描源身份: %w", err)
		}
		info, err := disk.OpenImageInfo(identity)
		if err != nil {
			return nil, err
		}
		registered = &verifiedSource{DiskReader: reader, fingerprint: fp, image: info}
	}
	ctx, finish, err := e.beginScan(callbacks.WithRegistration(context.Background()), registered)
	if err != nil {
		return nil, err
	}
	defer finish()

	startTime := time.Now()

	// 安全的进度回调包装（防止 nil panic）
	safeProgress := func(p types.ScanProgress) {
		if callbacks.OnProgress != nil {
			callbacks.OnProgress(p)
		}
	}

	// 立刻 emit 一个带 TotalBytes 的 init 进度，让前端 UI 显示磁盘大小（"0 B / 128 GB"
	// 而不是 v2.8.11 之前的"0 B / 0 B"）。后续 dispatcher 即使 emit 不带 TotalBytes，
	// app.go 的 mergeScanProgress 会保留这个值。
	totalDiskBytes, _ := reader.Size()
	safeProgress(types.ScanProgress{
		Phase:       "init",
		Percent:     0.5,
		TotalBytes:  totalDiskBytes,
		CurrentFile: "正在初始化扫描...",
	})

	// 安全的发现回调包装，同时收集结果
	safeFound := func(f *types.RecoveredFile) {
		if f == nil {
			return
		}
		// The carver and validation pass may still annotate the original file.
		snapshot := *f
		e.mu.Lock()
		e.results = append(e.results, &snapshot)
		e.mu.Unlock()
		if callbacks.OnFileFound != nil {
			callbacks.OnFileFound(&snapshot)
		}
	}

	// 选预算表：默认 fast（FS 阶段毫秒级，carver 占 86%）；取证模式 forensic（每个 brute-force
	// FS 占 ~25% 反映真实耗时）。
	budget := fastBudget
	if opts.IncludeDeletedPartitions {
		budget = forensicBudget
	}

	// phaseRange 把 phase-internal 0-100% 映射到全局进度条上 [start, end] 区间。
	// 替代之前散落各处的 `p.Percent = base + p.Percent * span` 硬编码，统一来源。
	phaseRange := func(start, end float64) func(types.ScanProgress) {
		span := end - start
		return func(p types.ScanProgress) {
			p.Percent = start + p.Percent*span/100.0
			safeProgress(p)
		}
	}

	var allFiles []*types.RecoveredFile
	// Only replay fully processed carving blocks. Filesystem enumeration runs
	// again to reconstruct extent, inode and MFT caches from the source.
	var replayed map[string]struct{}
	startOffset := e.popResumeCarverOffset()
	if callbacks.resumeOffset > 0 && callbacks.resumeOffset <= totalDiskBytes {
		startOffset = callbacks.resumeOffset
		replayed = make(map[string]struct{}, len(callbacks.resumeFiles))
		for _, f := range callbacks.resumeFiles {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			replayed[f.ID] = struct{}{}
			safeFound(f)
			allFiles = append(allFiles, f)
		}
	}

	// 根据模式执行不同的扫描策略
	switch mode {
	case types.ScanQuick:
		// 快速模式：仅 NTFS MFT 扫描
		logger.Info("扫描模式", "mode", "quick", "forensic", opts.IncludeDeletedPartitions)
		files, err := e.runNTFSScan(ctx, reader, 0, opts.IncludeDeletedPartitions, phaseRange(0, 95), safeFound)
		if err != nil {
			return nil, fmt.Errorf("NTFS 扫描失败: %w", err)
		}
		allFiles = append(allFiles, files...)

	case types.ScanDeep:
		// 深度模式：仅深度扫描
		logger.Info("扫描模式", "mode", "deep")
		files, err := e.runCarverScan(ctx, reader, startOffset, replayed, phaseRange(0, 95), safeFound)
		if err != nil {
			return nil, fmt.Errorf("深度扫描失败: %w", err)
		}
		allFiles = append(allFiles, files...)

	case types.ScanFull:
		// 完整模式：所有 FS scan + 深度扫描 + 验证
		logger.Info("扫描模式", "mode", "full", "forensic", opts.IncludeDeletedPartitions)

		// 阶段1: NTFS 扫描
		ntfsFiles, err := e.runNTFSScan(ctx, reader, 0, opts.IncludeDeletedPartitions, phaseRange(budget.ntfsStart, budget.ntfsEnd), safeFound)
		if err != nil {
			// NTFS 扫描失败不中断（磁盘本身可能是 exFAT / 只有 exFAT 分区）
			logger.Warn("NTFS 扫描失败 (继续后续 FS + 深度扫描)", "err", err)
		} else {
			allFiles = append(allFiles, ntfsFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.5: exFAT 扫描 —— 对 U 盘 / SD 卡 / 移动硬盘关键
		exfatFiles, exfatErr := e.runEXFATScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.exfatStart, budget.exfatEnd), safeFound)
		if exfatErr != nil {
			logger.Warn("exFAT 扫描失败或未发现 exFAT 分区", "err", exfatErr)
		} else {
			allFiles = append(allFiles, exfatFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.6: FAT12/16/32 扫描 —— 老 U 盘 / 老 SD 卡 / 老相机
		fatFiles, fatErr := e.runFATScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.fatStart, budget.fatEnd), safeFound)
		if fatErr != nil {
			logger.Warn("FAT 扫描失败或未发现 FAT 分区", "err", fatErr)
		} else {
			allFiles = append(allFiles, fatFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.7: ext2/3/4 扫描 —— Linux/Android 设备
		extFiles, extErr := e.runEXTScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.extStart, budget.extEnd), safeFound)
		if extErr != nil {
			logger.Warn("ext 扫描失败或未发现 ext 分区", "err", extErr)
		} else {
			allFiles = append(allFiles, extFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.8: APFS 卷文件枚举（macOS / iOS 系统盘）
		apfsFiles, apfsErr := e.runAPFSScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.apfsStart, budget.apfsEnd), safeFound)
		if apfsErr != nil {
			logger.Warn("APFS 扫描失败或未发现 APFS", "err", apfsErr)
		} else {
			allFiles = append(allFiles, apfsFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.9: HFS+ 卷文件枚举（老 macOS / Time Machine）
		hfsFiles, hfsErr := e.runHFSPlusScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.hfsplusStart, budget.hfsplusEnd), safeFound)
		if hfsErr != nil {
			logger.Warn("HFS+ 扫描失败或未发现 HFS+", "err", hfsErr)
		} else {
			allFiles = append(allFiles, hfsFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段1.95: Btrfs 卷文件枚举（Linux 较新发行版 / Synology / Facebook）
		btrFiles, btrErr := e.runBtrfsScan(ctx, reader, opts.IncludeDeletedPartitions, phaseRange(budget.btrfsStart, budget.btrfsEnd), safeFound)
		if btrErr != nil {
			logger.Warn("Btrfs 扫描失败或未发现 Btrfs", "err", btrErr)
		} else {
			allFiles = append(allFiles, btrFiles...)
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("扫描已取消")
		}

		// 阶段2: 深度扫描 (默认 9-95% / forensic 78-95%)
		carverFiles, err := e.runCarverScan(ctx, reader, startOffset, replayed, phaseRange(budget.carverStart, budget.carverEnd), safeFound)
		if err != nil {
			return nil, fmt.Errorf("深度扫描失败: %w", err)
		}
		allFiles = append(allFiles, carverFiles...)

	default:
		return nil, fmt.Errorf("未知扫描模式: %s", mode)
	}

	// All modes share validation. Stopping here preserves the completed
	// carving prefix without publishing a false scan completion.
	e.validateAll(ctx, allFiles, reader, phaseRange(budget.validateStart, budget.validateEnd))
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("扫描已取消: %w", err)
	}
	e.mu.Lock()
	e.results = allFiles
	e.mu.Unlock()
	// 构建扫描结果
	duration := time.Since(startTime).Seconds()
	totalSize, _ := reader.Size()
	e.mu.RLock()
	carving := e.carverEng
	e.mu.RUnlock()
	var skipped, filled int64
	var gaps []types.ScanGap
	if carving != nil {
		skipped, filled, gaps = carving.ReadFailures()
	}
	totalScanned := max(int64(0), totalSize-skipped-filled)

	stats := make(map[string]int)
	for _, f := range allFiles {
		stats[string(f.Category)]++
	}

	result := &types.ScanResult{
		Files:           allFiles,
		Duration:        duration,
		TotalScanned:    totalScanned,
		SkippedBytes:    skipped,
		ZeroFilledBytes: filled,
		Gaps:            gaps,
		Stats:           stats,
	}

	// 发送 100% 进度
	safeProgress(types.ScanProgress{
		Phase:           "complete",
		Percent:         100.0,
		TotalBytes:      totalSize,
		SkippedBytes:    skipped,
		ZeroFilledBytes: filled,
		BytesScanned:    totalScanned,
		FilesFound:      len(allFiles),
		Elapsed:         types.FormatDuration(duration),
	})

	logger.Info("扫描完成", "duration_seconds", duration, "files", len(allFiles))
	return result, nil
}

// runCarverScan 执行深度扫描
//
// 使用 carver.NewEngine(reader, sigDB, cfg) 创建引擎，
// 调用 carver.Scan(ctx, start, end, onProgress, onFound) 执行扫描，
// 其中 onProgress 的类型为 func(types.ScanProgress)。
//
// startOffset > 0 时走断点续扫：跳过前 startOffset 字节直接从那里开始 ——
// 适用于用户上次扫到一半关机，重启后从 session 里读出进度点继续。
func (e *Engine) runCarverScan(
	ctx context.Context,
	reader disk.DiskReader,
	startOffset int64,
	replayed map[string]struct{},
	onProgress func(types.ScanProgress),
	onFound func(*types.RecoveredFile),
) ([]*types.RecoveredFile, error) {

	logger.Info("开始深度扫描", "startOffset", startOffset)

	// 获取磁盘总大小
	totalSize, err := reader.Size()
	if err != nil {
		return nil, fmt.Errorf("获取磁盘大小失败: %w", err)
	}
	if startOffset < 0 {
		startOffset = 0
	}
	if startOffset > totalSize || (startOffset == totalSize && replayed == nil) {
		// 断点锚点已超过盘大小（扫描已完成？换盘了？）—— 从头重来
		startOffset = 0
	}

	// 创建 carver.Engine，传入默认配置
	cfg := carver.DefaultConfig()
	carverEngine := carver.NewEngine(reader, e.sigDB, cfg)
	e.mu.Lock()
	e.carverEng = carverEngine
	e.carverStartOffset = startOffset
	e.mu.Unlock()
	if startOffset == totalSize && replayed != nil {
		// Interrupted during validation after the final carving block.
		onProgress(types.ScanProgress{Phase: "carving", Percent: 100, TotalBytes: totalSize,
			BytesScanned: startOffset, FilesFound: len(replayed)})
		return nil, nil
	}

	// 调用 carver.Scan —— onProgress 类型为 func(types.ScanProgress)
	var files []*types.RecoveredFile
	var filesMu sync.Mutex

	err = carverEngine.Scan(ctx, startOffset, totalSize,
		func(p types.ScanProgress) {
			// Carver measures its suffix. Report the full medium to the UI,
			// but retain the speed and ETA measured from new reads only.
			if replayed != nil {
				p.Percent = (100*float64(startOffset) + p.Percent*float64(totalSize-startOffset)) / float64(totalSize)
				p.BytesScanned += startOffset
				p.TotalBytes = totalSize
				filesMu.Lock()
				p.FilesFound = len(replayed) + len(files)
				filesMu.Unlock()
			}
			onProgress(p)
		},
		func(f *types.RecoveredFile) {
			if f == nil {
				return
			}
			// A ZIP may be found again via its end-of-central-directory
			// record in the first uncommitted block after a restart.
			if _, ok := replayed[f.ID]; ok {
				return
			}
			filesMu.Lock()
			files = append(files, f)
			filesMu.Unlock()
			onFound(f)
		},
	)

	if err != nil {
		return files, fmt.Errorf("深度扫描失败: %w", err)
	}

	logger.Info("深度扫描完成", "files", len(files))
	return files, nil
}

// validateAll 验证所有找到的文件
//
// 创建 validator.Validator，遍历所有文件调用 Validate，
// 设置每个文件的 IsValid、Confidence、ValidationMsg，
// 进度由调用者映射到 95-100%。
func (e *Engine) validateAll(
	ctx context.Context,
	files []*types.RecoveredFile,
	reader disk.DiskReader,
	onProgress func(types.ScanProgress),
) {
	if len(files) == 0 {
		return
	}

	logger.Info("开始验证文件", "files", len(files))

	v := validator.NewValidator(reader)
	e.mu.Lock()
	e.valid = v
	e.mu.Unlock()

	total := len(files)
	validCount := 0

	// v2.8.37 perf: progress 节流。之前每个文件 emit 一次 ScanProgress，10 万文件 =
	// 10 万次 wailsRuntime.EventsEmit。Wails 走 JSON marshal → IPC → 前端 React render，
	// 单次 ~50μs，10 万次累计 ~5 秒 CPU + render 抖动让用户体验差。
	// 节流：每 500 文件 OR 每 200ms emit 一次（首次和最后一次永远 emit）。
	const progressBatchSize = 500
	const progressMinInterval = 200 * time.Millisecond
	lastEmit := time.Now()

	for i, file := range files {
		if ctx.Err() != nil {
			return
		}
		var result validator.Result
		residentHandled := false

		if file != nil && file.Source == "ntfs" {
			e.mu.RLock()
			source, ok := e.ntfsSources[file.ID]
			e.mu.RUnlock()

			if ok && source.Entry != nil && source.Entry.IsResident && len(source.Entry.ResidentData) > 0 {
				result = validator.Result{
					IsValid:    true,
					Confidence: 0.95,
					Message:    "MFT 驻留数据，可直接恢复",
				}
				residentHandled = true
			}
		}

		if !residentHandled {
			// 扫描阶段批量验证走 Fast：10 万级文件从分钟级降到秒级。
			// 真解码交给 Recover 阶段（见 recoverValidator.ValidateDeep）。
			result = v.ValidateFast(file)
		}

		// Validate 内部已设置 file 的字段，但这里确保一致性
		file.IsValid = result.IsValid
		file.Confidence = result.Confidence
		file.ValidationMsg = result.Message

		if result.IsValid {
			validCount++
		}

		// 节流过的进度上报
		if onProgress != nil {
			isFirst := i == 0
			isLast := i == total-1
			countThresholdHit := (i+1)%progressBatchSize == 0
			timeThresholdHit := time.Since(lastEmit) >= progressMinInterval
			if isFirst || isLast || countThresholdHit || timeThresholdHit {
				percent := float64(i+1) / float64(total) * 100.0
				onProgress(types.ScanProgress{
					Phase:       "validating",
					Percent:     percent,
					FilesFound:  total,
					CurrentFile: fmt.Sprintf("验证文件 %d/%d", i+1, total),
				})
				lastEmit = time.Now()
			}
		}
	}

	logger.Info("验证完成", "valid", validCount, "total", total)
}

// GetLastRecoveryResult 返回最近一次恢复的每文件记录（按失败在前排序便于前端展示）。
func (e *Engine) GetLastRecoveryResult() []*FileRecoveryRecord {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if len(e.lastRecovery) == 0 {
		return nil
	}
	out := make([]*FileRecoveryRecord, len(e.lastRecovery))
	copy(out, e.lastRecovery)
	return out
}

// SetLastRecoveryForTesting 仅供单元测试使用 —— 让上层（如 app 层）的
// "拿上次恢复记录、走某条路径" 集成测试不用真跑一次完整恢复就能构造前置状态。
// 名字带 ForTesting 后缀 + godoc 直说"仅测试" 是 Go 社区标准做法，避免误用。
func (e *Engine) SetLastRecoveryForTesting(records []*FileRecoveryRecord) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.lastRecovery = records
}

// FailedRecoveryFileIDs 返回最近一次恢复中状态为 failed / partial / skipped 的文件 ID。
func (e *Engine) FailedRecoveryFileIDs() []string {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var ids []string
	for _, r := range e.lastRecovery {
		if r.State == RecoveryStateFailed || r.State == RecoveryStatePartial || r.State == RecoveryStateSkipped {
			ids = append(ids, r.FileID)
		}
	}
	return ids
}

// SetLocalSource v2.8.54: 标记当前 engine 的扫描来源是本地目录
// (ADB pull / 用户拖入目录的文件)。让 ValidateRecoveryTarget 知道有数据源,
// 避免误报"尚未执行扫描"。
//
// 调用方（App.enumerateLocalAsRecovered）在 walk 前调一次。Shutdown / 新扫描
// 起来时应 SetLocalSource("") 清空，避免污染下一次。
func (e *Engine) SetLocalSource(dir string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.localSourceDir = dir
}

// BadSectors 返回本次扫描期间 ResilientReader 跳过的坏扇区清单
// （没扫描过或 Scan 用自定义 reader 时返回 nil）。
func (e *Engine) BadSectors() []disk.BadSector {
	e.mu.RLock()
	rr := e.resilientReader
	e.mu.RUnlock()
	if rr == nil {
		return nil
	}
	return rr.BadSectors()
}

// SetResumeCarverOffset 设置下一次 Scan 启动时 carver 的起始偏移。
// 典型用途：用户点击 WelcomePage 的"从断点继续扫描"按钮，App 层读 session.json
// 里的 CarverResumeOffset 调此方法 → 然后 StartScan，engine 会消费一次。
func (e *Engine) SetResumeCarverOffset(offset int64) {
	if offset < 0 {
		offset = 0
	}
	e.mu.Lock()
	e.nextResumeCarverOffset = offset
	e.mu.Unlock()
}

// popResumeCarverOffset 读出并清零下次 Scan 的 carver 起点（消费一次）
func (e *Engine) popResumeCarverOffset() int64 {
	e.mu.Lock()
	off := e.nextResumeCarverOffset
	e.nextResumeCarverOffset = 0
	e.mu.Unlock()
	return off
}

// CurrentCarverOffset 返回本次扫描 carver 已执行完所有发现回调的连续区间结束偏移（断点续扫锚点）。
// 扫描中每 5s 被 app.persistLoop 读取写入 session.json；用户下次打开可从此位置继续。
// 未在 carver 阶段时返回 0。
func (e *Engine) CurrentCarverOffset() int64 {
	e.mu.RLock()
	c := e.carverEng
	start := e.carverStartOffset
	e.mu.RUnlock()
	if c == nil {
		return 0
	}
	return start + c.CommittedBytes()
}

// Stop 取消正在进行的扫描，并**同步等待**扫描 goroutine 真正退出。
//
// v2.8.24 结构性重写 —— 弃掉 v2.8.20 的"poll e.scanning 10s timeout"模式。
// 那种模式的致命缺陷：timeout 触发后 Stop 返回成功，前端 await 解锁、UI 显示"已停"，
// 但 scan goroutine 还活着持续读盘。用户看到的就是"暂停后磁盘仍 3.4 GB/s 直到杀进程"。
//
// 新模式 —— 用 done channel 做硬同步：
//  1. cancel context — 通知所有 ctx.Done() 监听者
//  2. reader.Cancel() — 强制关 handle，让所有 in-flight 和未来的 ReadFile 都 fail
//  3. **<-scanDone** — 等到 ScanWithReaderOptions 的 defer 真正跑完才返回
//
// 没有隐式 timeout：如果 goroutine 真卡死，Stop 也卡住、前端 IPC 也挂起 ——
// 用户会看到 UI "停止中..." 而不是被骗成"已停"。这比谎报状态好得多。
//
// 配合 v2.8.23 的 windowsReader.Cancel 关 handle + ResilientReader 透传 ErrReaderCancelled，
// goroutine 实际会在毫秒级退出 —— done channel 立刻 close，Stop 立刻返回。timeout
// 不该发生；如果真发生了，本身就是要修的 bug，不能被 fallback 静默吞掉。
func (e *Engine) Stop() {
	// v2.8.25: 单次 RLock 读所有"扫描启动"状态字段，由 ScanWithReaderOptions 保证
	// 它们在同一个 mu 段内原子初始化 —— 不存在 cancel/done 部分可见的中间态。
	cancel, reader, done := e.snapshotScanState()

	// 防御性 50ms 等待：调用方（典型是 app.go startScanInternal）应该等 IsScanning
	// 后再返回再让用户能点 Stop —— 但如果有人直接绕 app 层调 Engine.Stop（CLI / 测试 /
	// 未来的新接口），仍可能落在 scan goroutine 还没跑到第一个 mu.Lock 的窗口里。
	// 那种情况 done=nil；这里 50ms 内 poll 一下，让 scan 有机会登记。
	//
	// 注意：这跟 v2.8.20 那个 10s timeout 撒谎 fallback 不是一码事。这里是"等扫描启动"
	// 不是"等扫描结束"；结束仍然走 <-done 无 timeout。
	if done == nil {
		deadline := time.Now().Add(50 * time.Millisecond)
		for time.Now().Before(deadline) {
			time.Sleep(2 * time.Millisecond)
			cancel, reader, done = e.snapshotScanState()
			if done != nil {
				break
			}
		}
		if done == nil {
			// 真没扫描在跑 —— 用户在没 scan 的状态点了 stop（合法 no-op）
			return
		}
	}

	if cancel != nil {
		logger.Info("正在取消扫描")
		cancel()
		if c, ok := reader.(disk.Canceller); ok {
			_ = c.Cancel()
		}
	}

	// 同步等扫描 goroutine 真正退出 —— done close = ScanWithReaderOptions defer 跑完
	// = 所有子 goroutine（carver IO / workers / collector / progress / validate / etc.）都退了
	// = 没有任何代码还在调 reader.ReadAt
	//
	// 没 timeout。卡住 = 我们有 bug 要修，不能假装 OK。
	<-done
	logger.Info("Stop: 扫描已真正退出")
}

// snapshotScanState 在一次 RLock 里读出"启动状态"三件套，保证三者来自同一时间点。
// 由 ScanWithReaderOptions 的"单 mu 段原子初始化"保证：要么全 nil、要么全非 nil。
func (e *Engine) snapshotScanState() (context.CancelFunc, disk.DiskReader, chan struct{}) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.scanCancel, e.reader, e.scanDone
}

// StopRecovery 取消正在进行的恢复操作
func (e *Engine) StopRecovery() {
	e.mu.RLock()
	defer e.mu.RUnlock()
	cancel := e.recoverCancel

	if cancel != nil {
		logger.Info("正在取消恢复操作")
		cancel()
	}
}

// Results 返回当前扫描结果
func (e *Engine) Results() *types.ScanResult {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if len(e.results) == 0 {
		return &types.ScanResult{
			Files: []*types.RecoveredFile{},
			Stats: make(map[string]int),
		}
	}

	stats := make(map[string]int)
	for _, f := range e.results {
		stats[string(f.Category)]++
	}

	return &types.ScanResult{
		Files: e.results,
		Stats: stats,
	}
}

// Shutdown 关闭引擎，释放所有资源
func (e *Engine) Shutdown() {
	logger.Info("正在关闭引擎")

	e.mu.Lock()
	e.closed = true
	scanning := e.scanning
	e.mu.Unlock()
	if scanning {
		e.Stop()
	}
	e.StopRecovery()
	e.activeReads.Wait()

	e.mu.Lock()
	defer e.mu.Unlock()
	e.resetSourcesLocked()
	// FileVault VEK 是用户密码解出的卷加密密钥 —— 必须显式置 nil，
	// 否则即便 process exit 也可能在 swap / coredump 里泄露。
	for k := range e.apfsVEKs {
		// 先把字节零化再 delete，防止 GC 之前从 dump 里拣回来
		if k2 := e.apfsVEKs[k]; k2 != nil {
			for i := range k2 {
				k2[i] = 0
			}
		}
		delete(e.apfsVEKs, k)
	}
	e.apfsVEKs = nil

	logger.Info("引擎已关闭")
}

// categorizeByExtension 根据文件扩展名推断分类
func categorizeByExtension(ext string) types.FileCategory {
	switch ext {
	case "jpg", "jpeg", "png", "gif", "bmp", "tiff", "tif", "webp", "svg", "ico",
		"raw", "cr2", "cr3", "nef", "arw", "dng", "orf", "rw2", "raf", "pef",
		"psd", "heic", "heif", "avif":
		return types.CategoryImage
	case "pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "rtf", "odt", "ods", "odp",
		"csv", "md", "html", "htm", "xml", "json", "epub", "eml", "msg":
		return types.CategoryDocument
	case "mp4", "avi", "mkv", "mov", "wmv", "flv", "webm", "m4v", "mpg", "mpeg", "3gp", "3g2", "ts", "vob":
		return types.CategoryVideo
	case "mp3", "wav", "flac", "aac", "ogg", "wma", "m4a", "m4b", "opus", "aiff", "ape", "mid", "midi":
		return types.CategoryAudio
	case "zip", "rar", "7z", "tar", "gz", "bz2", "xz", "iso", "dmg", "cab", "zst":
		return types.CategoryArchive
	case "db", "sqlite", "sqlite3", "mdb", "accdb", "sql", "dbf":
		return types.CategoryDatabase
	default:
		return types.CategoryOther
	}
}

// cacheStatsProvider 是任何带 sector cache 的 reader 的能力契约。
// luks.DecryptedReader / bitlocker.DecryptingReader 都实现了这个签名。
type cacheStatsProvider interface {
	CacheStats() disk.CacheStats
}

// EncryptedReaderCacheStats 返回当前扫描所用加密 reader 的 sector 缓存命中率。
// 当前 reader 不是加密类型（NTFS 直扫物理盘等）时返回 (CacheStats{}, false)。
//
// 给前端 UI 显示"加密卷扫描缓存命中率 87%（4MB / 32MB 容量）"用。
func (e *Engine) EncryptedReaderCacheStats() (disk.CacheStats, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.cacheStatsReader == nil {
		return disk.CacheStats{}, false
	}
	return e.cacheStatsReader.CacheStats(), true
}
