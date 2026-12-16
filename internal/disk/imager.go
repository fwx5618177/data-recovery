package disk

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// ImageProgress 是镜像过程的实时状态，供 UI 更新进度条。
//
// v2.8.34 加 JSON tag —— 之前裸字段，作为 "imaging:progress" 事件 payload 时
// 前端读 p.bytesTotal / p.speed 全 undefined，整盘 dump 进度条不动。
type ImageProgress struct {
	BytesTotal    int64   `json:"bytesTotal"` // 源盘总字节数
	BytesRead     int64   `json:"bytesRead"`  // 已尝试读取的字节数（含坏道跳过部分）
	BytesOK       int64   `json:"bytesOK"`    // 读取成功的字节数
	BytesBad      int64   `json:"bytesBad"`   // 坏道/读取失败被填零的字节数
	ElapsedSec    float64 `json:"elapsedSec"`
	Speed         int64   `json:"speed"` // bytes/sec（基于最近区间）
	ETASec        float64 `json:"etaSec"`
	CurrentOffset int64   `json:"currentOffset"`
}

// ImageOptions 镜像选项。默认值就已经是行业合理做法。
type ImageOptions struct {
	// OnGap reports actual zero replacements in source order.
	OnGap func(offset, size int64)
	// ChunkSize 顺利读取时的块大小。默认 4MB，够用且对顺序读友好
	ChunkSize int64
	// FallbackChunkSize 为二分读取的优先对齐粒度，默认 4 KiB。
	// 继续失败时细分到逻辑扇区。
	FallbackChunkSize int64
	// MaxBadBytesPercent 允许的坏道比例上限（0-1），超过直接放弃整个镜像。
	// 默认 0.10 = 10%；坏到这程度的盘通常需要 ddrescue 或专业数据恢复服务
	MaxBadBytesPercent float64
	// ProgressInterval 两次进度回调最小间隔；默认 1 秒
	ProgressInterval time.Duration
}

// DefaultImageOptions 行业合理默认。
func DefaultImageOptions() ImageOptions {
	return ImageOptions{
		ChunkSize:          4 * 1024 * 1024,
		FallbackChunkSize:  4 * 1024,
		MaxBadBytesPercent: 0.10,
		ProgressInterval:   time.Second,
	}
}

// DumpDiskToImage 把 src 里的所有字节顺序复制到 dstPath 产生一个镜像文件。
//
// 这是业界 image-first 工作流的关键一步：
//   - 源盘以只读方式采集，失败区间可能重读，随后就可以放回保险箱不再动
//   - 后续任意扫描工具（本项目 / PhotoRec / DMDE 等）都跑在镜像上
//   - 重试不同参数 / 不同工具不用再折磨源盘，尤其对老 HDD 非常关键
//
// 大块读失败时按对齐区间二分，直到逻辑扇区。只替换仍不可读的扇区。
// 设备断开、用户取消或达到错误预算时停止。严重机械故障请先停止读取。
func DumpDiskToImage(
	ctx context.Context,
	src DiskReader,
	dstPath string,
	opts ImageOptions,
	progress func(ImageProgress),
) (int64, error) {
	// 镜像器自己记录重试和补零，不能让外层容错读取器把缺失字节当成成功。
	if resilient, ok := src.(*ResilientReader); ok {
		src = resilient.underlying
	}
	if opts.ChunkSize <= 0 {
		opts.ChunkSize = 4 * 1024 * 1024
	}
	// Stop subdivision at the device's logical sector, including 4Kn.
	sector := int64(src.SectorSize())
	if sector < 512 || sector > 65536 || sector&(sector-1) != 0 {
		sector = 512
	}
	// Keep every nonterminal request aligned on native-sector devices.
	opts.ChunkSize = max(sector, opts.ChunkSize/sector*sector)
	if opts.FallbackChunkSize <= 0 {
		opts.FallbackChunkSize = 4 * 1024
	}
	if opts.FallbackChunkSize > opts.ChunkSize {
		opts.FallbackChunkSize = opts.ChunkSize
	}
	if opts.MaxBadBytesPercent <= 0 {
		opts.MaxBadBytesPercent = 0.10
	}
	if opts.ProgressInterval <= 0 {
		opts.ProgressInterval = time.Second
	}

	total, err := src.Size()
	if err != nil {
		return 0, fmt.Errorf("读取源盘大小失败: %w", err)
	}
	if total <= 0 {
		return 0, fmt.Errorf("源盘大小无效: %d", total)
	}

	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// Check the parent before creating or allocating any bytes on the destination.
	dstPath = filepath.Clean(dstPath)
	sources := SourcePaths(src)
	if len(sources) == 0 {
		return 0, fmt.Errorf("无法确认镜像源盘")
	}
	for _, source := range sources {
		if err := ValidateOutputPath(source, filepath.Dir(dstPath)); err != nil {
			return 0, err
		}
	}

	// O_EXCL 防止不小心覆盖已有文件——镜像一旦覆盖就没了
	dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, fmt.Errorf("创建镜像文件失败 [%s]: %w", dstPath, err)
	}
	defer dst.Close()

	// 预分配：Unix sparse、Windows 会真分配。失败不致命，继续就是
	_ = dst.Truncate(total)

	var (
		bytesRead atomic.Int64
		bytesOK   atomic.Int64
		bytesBad  atomic.Int64
	)

	startTime := time.Now()
	lastReport := startTime
	lastReportBytes := int64(0)
	badLimit := int64(float64(total) * opts.MaxBadBytesPercent)

	emitProgress := func(offset int64, force bool) {
		if progress == nil {
			return
		}
		now := time.Now()
		if !force && now.Sub(lastReport) < opts.ProgressInterval {
			return
		}
		elapsed := now.Sub(startTime).Seconds()
		read := bytesRead.Load()
		ok := bytesOK.Load()
		bad := bytesBad.Load()

		var speed int64
		if delta := now.Sub(lastReport).Seconds(); delta > 0 {
			speed = int64(float64(read-lastReportBytes) / delta)
		}
		var eta float64
		if speed > 0 && total > read {
			eta = float64(total-read) / float64(speed)
		}
		progress(ImageProgress{
			BytesTotal:    total,
			BytesRead:     read,
			BytesOK:       ok,
			BytesBad:      bad,
			ElapsedSec:    elapsed,
			Speed:         speed,
			ETASec:        eta,
			CurrentOffset: offset,
		})
		lastReport = now
		lastReportBytes = read
	}

	buf := make([]byte, opts.ChunkSize)
	// Walk the failed interval in source order. A binary split avoids
	// rereading every 4 KiB of a large chunk after a single media error.
	var rescue func(int64, []byte) error
	rescue = func(off int64, p []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A failing ReaderAt can still return a trustworthy prefix. Commit
		// whole sectors before narrowing the unread tail. Iterate to avoid
		// unbounded recursion when each request returns just one sector.
		bad := false
		for {
			n, err := src.ReadAt(p, off)
			if n < 0 || n > len(p) {
				return fmt.Errorf("无效的镜像读取长度 %d", n)
			}
			if n == len(p) {
				if err == nil || err == io.EOF {
					break
				}
				// A full buffer with a media error has no trustworthy short-read boundary.
				n = 0
			}
			n = n / int(sector) * int(sector)
			if n > 0 {
				if _, e := dst.WriteAt(p[:n], off); e != nil {
					return fmt.Errorf("写入镜像失败 (offset=%d): %w", off, e)
				}
				off += int64(n)
				bytesRead.Add(int64(n))
				bytesOK.Add(int64(n))
				emitProgress(off, false)
				p = p[n:]
			}
			if IsReaderUnavailable(err) {
				return fmt.Errorf("镜像源不可用: %w", err)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if n == 0 {
				bad = true
				break
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if bad && int64(len(p)) > sector {
			split := (int64(len(p)) / 2 / sector) * sector
			if int64(len(p)) > opts.FallbackChunkSize && opts.FallbackChunkSize >= sector && opts.FallbackChunkSize%sector == 0 {
				split = max(opts.FallbackChunkSize, split/opts.FallbackChunkSize*opts.FallbackChunkSize)
			}
			split = max(split, sector)
			if err := rescue(off, p[:split]); err != nil {
				return err
			}
			return rescue(off+split, p[split:])
		}
		if bad {
			clear(p)
		}
		if _, err := dst.WriteAt(p, off); err != nil {
			return fmt.Errorf("写入镜像失败 (offset=%d): %w", off, err)
		}
		size := int64(len(p))
		bytesRead.Add(size)
		if bad {
			bytesBad.Add(size)
			if opts.OnGap != nil {
				opts.OnGap(off, size)
			}
			if bytesBad.Load() > badLimit {
				return fmt.Errorf("坏道累计 %s 超过上限 %s（%.0f%%），建议改用 ddrescue 处理物理损坏盘", formatBytes(bytesBad.Load()), formatBytes(badLimit), opts.MaxBadBytesPercent*100)
			}
		} else {
			bytesOK.Add(size)
		}
		emitProgress(off+size, false)
		return nil
	}

	offset := int64(0)
	for offset < total {
		if err := ctx.Err(); err != nil {
			emitProgress(offset, true)
			return offset, err
		}

		chunkSize := opts.ChunkSize
		if offset+chunkSize > total {
			chunkSize = total - offset
		}

		if err := rescue(offset, buf[:chunkSize]); err != nil {
			emitProgress(bytesRead.Load(), true)
			return bytesRead.Load(), err
		}
		offset += chunkSize
	}

	emitProgress(offset, true)
	if err := dst.Sync(); err != nil {
		return offset, fmt.Errorf("fsync 镜像失败: %w", err)
	}
	return offset, nil
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for i := n / unit; i >= unit; i /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
