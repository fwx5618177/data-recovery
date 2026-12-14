package recovery

import (
	"context"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"data-recovery/internal/apfs"
	"data-recovery/internal/disk"
	"data-recovery/internal/types"
)

// apfsRecoverySource 保存 APFS 文件恢复所需信息：extent 列表 + 容器偏移 + block size
type apfsRecoverySource struct {
	ContainerOffset int64
	BlockSize       uint32
	Extents         []apfs.FileExtentRecord
	LogicalSize     uint64
	Encrypted       bool
	VolumeUUID      [16]byte
}

// runAPFSScan 执行 APFS 卷的文件枚举：
//
//  1. 全盘找 APFS 容器
//  2. 每个容器 LoadOmap → 拿到 (vOID → pAddr) 映射
//  3. 对每个未加密卷：用 omap 解出 root tree 物理位置 → FSTreeCrawler.Crawl
//  4. EnumerateFiles 拍平成 (path, inode, extents) 列表 → RecoveredFile
//
// 加密卷（FileVault）跳过：需要 keybag 解出 VEK 才能读 fs tree（fs tree 节点本身也加密）。
//
// includeDeletedPartitions=true 启用 brute-force 找已删除/孤立的 APFS 容器残骸。
func (e *Engine) runAPFSScan(
	ctx context.Context,
	reader disk.DiskReader,
	includeDeletedPartitions bool,
	onProgress func(types.ScanProgress),
	onFound func(*types.RecoveredFile),
) ([]*types.RecoveredFile, error) {
	logger.Info("开始 APFS 扫描", "brute_force", includeDeletedPartitions)

	if onProgress != nil {
		onProgress(types.ScanProgress{
			Phase:       "apfs",
			Percent:     0.5,
			CurrentFile: "正在查找 APFS 容器...",
		})
	}

	containers, err := apfs.NewScanner(reader).FindContainers(ctx, apfs.FindOptions{
		BruteForce: includeDeletedPartitions,
		OnProgress: func(scanned, total int64) {
			if onProgress == nil || total <= 0 {
				return
			}
			percent := float64(scanned) / float64(total) * 50.0
			if percent < 0.5 {
				percent = 0.5
			}
			onProgress(types.ScanProgress{
				Phase:        "apfs",
				Percent:      percent,
				BytesScanned: scanned,
				TotalBytes:   total,
				CurrentFile:  fmt.Sprintf("正在查找已删除 APFS 容器… %s / %s", types.FormatSize(scanned), types.FormatSize(total)),
			})
		},
	})
	if err != nil {
		return nil, err
	}
	if len(containers) == 0 {
		return nil, fmt.Errorf("未发现 APFS 卷")
	}

	var (
		mu    sync.Mutex
		files []*types.RecoveredFile
	)
	emit := func(rf *types.RecoveredFile, src apfsRecoverySource) {
		mu.Lock()
		files = append(files, rf)
		mu.Unlock()
		e.cacheAPFSSource(rf.ID, src)
		if onFound != nil {
			onFound(rf)
		}
	}

	for ci, c := range containers {
		if ctx.Err() != nil {
			return files, ctx.Err()
		}
		if onProgress != nil {
			onProgress(types.ScanProgress{
				Phase:       "apfs",
				Percent:     float64(ci) / float64(len(containers)) * 100,
				CurrentFile: fmt.Sprintf("APFS 容器 %d/%d @0x%X 加载 omap", ci+1, len(containers), c.Offset),
			})
		}

		omap, err := apfs.LoadOmap(reader, c.Offset, c.BlockSize, c.OmapOID)
		if err != nil || len(omap) == 0 {
			logger.Warn("APFS omap 加载失败（跳过本容器）", "container", c.Offset, "err", err)
			continue
		}

		c := c // pin loop var
		// 单容器内多卷并发：典型 Mac 系统盘有 system / data / preboot / recovery / vm
		// 等 4-8 个卷；并发能 2-4× 加速。Worker 数 ∩ 4 是 HDD 友好上限。
		concurrency := runtime.NumCPU()
		if concurrency > len(c.Volumes) {
			concurrency = len(c.Volumes)
		}
		if concurrency > 4 {
			concurrency = 4
		}
		if concurrency < 1 {
			concurrency = 1
		}

		jobs := make(chan int, len(c.Volumes))
		for vi := range c.Volumes {
			jobs <- vi
		}
		close(jobs)

		var wg sync.WaitGroup
		for w := 0; w < concurrency; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for vi := range jobs {
					if ctx.Err() != nil {
						return
					}
					v := c.Volumes[vi]
					scanAPFSVolume(e, reader, c, v, omap, emit)
				}
			}()
		}
		wg.Wait()
	}
	if onProgress != nil {
		onProgress(types.ScanProgress{Phase: "apfs", Percent: 100, FilesFound: len(files)})
	}
	logger.Info("APFS 扫描完成", "files", len(files))
	return files, nil
}

// scanAPFSVolume 扫描单个 APFS 卷（FileVault 走 EncryptedReader；普通卷直读）。
// 把 emit 抽出来后这里逻辑纯净 — 给 worker pool 调用。
func scanAPFSVolume(
	e *Engine,
	reader disk.DiskReader,
	c *apfs.Container,
	v apfs.Volume,
	omap map[uint64]apfs.OmapEntry,
	emit func(*types.RecoveredFile, apfsRecoverySource),
) {
	if v.IsEncrypted {
		vek := e.getAPFSVEK(v.UUID)
		if vek == nil {
			logger.Info("APFS 卷加密（FileVault）— 未提供 VEK，fs tree 不可读，跳过",
				"name", v.Name, "uuid", fmt.Sprintf("%X", v.UUID))
			return
		}
		encReader, err := apfs.NewEncryptedReader(reader, vek, c.BlockSize, c.Offset)
		if err != nil {
			logger.Warn("FileVault EncryptedReader 构造失败", "vol", v.Name, "err", err)
			return
		}
		if v.RootTreeOID == 0 {
			return
		}
		crawler := apfs.NewFSTreeCrawler(encReader, c.Offset, c.BlockSize, omap)
		if err := crawler.Crawl(v.RootTreeOID); err != nil {
			logger.Warn("FileVault fs tree 遍历失败", "vol", v.Name, "err", err)
			return
		}
		for _, ent := range crawler.EnumerateFiles() {
			if ent.IsDir {
				continue
			}
			rf := apfsEntryToRecoveredFile(ent, c, &v)
			if rf == nil {
				continue
			}
			rf.Description += " (FileVault 解密后)"
			emit(rf, apfsRecoverySource{
				ContainerOffset: c.Offset,
				BlockSize:       c.BlockSize,
				Extents:         ent.Extents,
				Encrypted:       true, VolumeUUID: v.UUID,
			})
		}
		return
	}

	if v.RootTreeOID == 0 {
		return
	}
	crawler := apfs.NewFSTreeCrawler(reader, c.Offset, c.BlockSize, omap)
	if err := crawler.Crawl(v.RootTreeOID); err != nil {
		logger.Warn("APFS 卷 fs tree 遍历失败", "vol", v.Name, "err", err)
		return
	}
	perVol := 0
	for _, ent := range crawler.EnumerateFiles() {
		if ent.IsDir {
			continue
		}
		rf := apfsEntryToRecoveredFile(ent, c, &v)
		if rf == nil {
			continue
		}
		emit(rf, apfsRecoverySource{
			ContainerOffset: c.Offset,
			BlockSize:       c.BlockSize,
			Extents:         ent.Extents,
			LogicalSize:     0,
		})
		perVol++
	}
	logger.Info("APFS 卷扫描完成", "vol", v.Name, "files", perVol)
}

func apfsEntryToRecoveredFile(ent apfs.FileEntry, c *apfs.Container, v *apfs.Volume) *types.RecoveredFile {
	if ent.Inode == nil {
		return nil
	}
	name := filepath.Base(ent.Path)
	if name == "" || name == "/" {
		return nil
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	category := categorizeByExtension(ext)

	id := fmt.Sprintf("apfs_%X_%X_%d", c.Offset, v.UUID, ent.Inode.ObjID)
	desc := fmt.Sprintf("APFS / 卷 %q", v.Name)

	// 用 extent 累计算文件总大小（inode 里 size 可能是未必同步的字段）
	var size int64
	for _, ex := range ent.Extents {
		size += int64(ex.Length)
	}

	var birth time.Time
	if n := ent.Inode.CreateTime; n > 0 && n <= math.MaxInt64 {
		birth = time.Unix(0, int64(n)).UTC()
	}
	return &types.RecoveredFile{
		ID: id, Source: "apfs", CreatedTime: timePtrIfNonZero(birth),
		FileName:     name,
		Extension:    ext,
		Category:     category,
		Size:         size,
		SizeHuman:    types.FormatSize(size),
		Offset:       0,
		Confidence:   0.0,
		IsDeleted:    false,
		OriginalPath: ent.Path,
		Description:  desc,
	}
}

func (e *Engine) cacheAPFSSource(id string, src apfsRecoverySource) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.apfsSources == nil {
		e.apfsSources = make(map[string]apfsRecoverySource)
	}
	e.apfsSources[id] = src
}

// recoverAPFSFile maps extents against the current recovery reader. Only a
// physical block number of zero denotes a hole in the APFS extent list.
func (e *Engine) recoverAPFSFile(w *SafeWriter, f *types.RecoveredFile, path string) error {
	e.mu.RLock()
	src, ok := e.apfsSources[f.ID]
	e.mu.RUnlock()
	if !ok || src.BlockSize == 0 || src.ContainerOffset < 0 || src.LogicalSize > math.MaxInt64 || f.Size < 0 {
		return fmt.Errorf("APFS 恢复源无效 (ID=%s)", f.ID)
	}
	reader := w.reader
	if src.Encrypted {
		enc, err := apfs.NewEncryptedReader(reader, e.getAPFSVEK(src.VolumeUUID), src.BlockSize, src.ContainerOffset)
		if err != nil {
			return err
		}
		reader = enc
	}
	size := f.Size
	if src.LogicalSize > 0 {
		size = int64(src.LogicalSize)
	}
	return w.output(f, path, size, func(out io.Writer) error {
		buf := make([]byte, min(int64(w.bufSize), size))
		var pos int64
		for _, ext := range src.Extents {
			if pos == size {
				break
			}
			if ext.LogicalOffset != uint64(pos) || ext.PhysicalBlock > uint64(math.MaxInt64-src.ContainerOffset)/uint64(src.BlockSize) {
				return fmt.Errorf("APFS extent 映射无效，偏移 %d", pos)
			}
			offset := src.ContainerOffset + int64(ext.PhysicalBlock)*int64(src.BlockSize)
			length := int64(min(ext.Length, uint64(size-pos)))
			if err := streamRange(out, reader, offset, length, ext.PhysicalBlock == 0, buf); err != nil {
				return err
			}
			pos += length
		}
		return nil
	})
}
