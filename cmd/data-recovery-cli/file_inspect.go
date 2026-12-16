package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"data-recovery/internal/bitlocker"
	"data-recovery/internal/disk"
	"data-recovery/internal/ntfs"
)

func inspectSource(ctx context.Context, opt fileOptions, out map[string]any) error {
	out["drivePath"] = opt.input
	src := disk.NewReader(opt.input)
	if err := disk.OpenWithTimeout(src, 10*time.Second); err != nil {
		return err
	}
	defer src.Close()
	reader := disk.NewTimeoutReader(src, 10*time.Second)
	stop := context.AfterFunc(ctx, func() { _ = reader.Cancel() })
	defer stop()
	if err := ctx.Err(); err != nil {
		return err
	}
	switch opt.command {
	case "clone":
		out["output"] = opt.output
		var progress disk.ImageProgress
		type gap struct {
			Offset int64 `json:"offset"`
			Length int64 `json:"length"`
		}
		gaps := make([]gap, 0)
		opt.image.OnGap = func(off, size int64) {
			if n := len(gaps); n > 0 && gaps[n-1].Offset+gaps[n-1].Length == off {
				gaps[n-1].Length += size
			} else if n < 4096 {
				gaps = append(gaps, gap{off, size})
			} else {
				out["gapsTruncated"] = true
			}
		}
		written, err := disk.DumpDiskToImage(ctx, reader, opt.output, opt.image, func(p disk.ImageProgress) {
			progress = p
			fmt.Fprintf(os.Stderr, "\r[clone] %d/%d bytes, bad=%d", p.BytesRead, p.BytesTotal, p.BytesBad)
		})
		fmt.Fprintln(os.Stderr)
		out["zeroFilledRanges"] = gaps
		out["bytesWritten"], out["progress"] = written, progress
		if err == nil && progress.BytesBad > 0 {
			return errPartial
		}
		return err
	case "bitlocker-detect":
		scanner := bitlocker.NewScanner(reader)
		var vols []*bitlocker.Volume
		var err error
		if opt.deep {
			vols, err = scanner.FindVolumes()
		} else {
			vols, err = scanner.FindVolumesFast()
		}
		if vols == nil {
			vols = []*bitlocker.Volume{}
		}
		out["deep"], out["volumes"] = opt.deep, vols
		return err
	default:
		return listUSN(ctx, reader, opt.maxBytes, out)
	}
}

// ScanMFT deliberately tolerates unreadable entries for file recovery.
// A diagnostic query must not turn those errors into a clean empty list.
type mftQueryReader struct {
	disk.DiskReader
	cancel   context.CancelFunc
	firstErr error
}

func (r *mftQueryReader) ReadAt(data []byte, off int64) (int, error) {
	if r.firstErr != nil {
		return 0, r.firstErr
	}
	n, err := r.DiskReader.ReadAt(data, off)
	if n == len(data) && (err == nil || err == io.EOF) {
		return n, nil
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	r.firstErr = fmt.Errorf("MFT 读取偏移 %d: %w", off, err)
	r.cancel()
	return n, r.firstErr
}

func listUSN(ctx context.Context, reader disk.DiskReader, limit int64, out map[string]any) error {
	out["scannedBytes"], out["maxBytes"], out["journalFound"] = int64(0), limit, false
	out["deletedFiles"], out["deletedCount"] = []ntfs.DeletedFileEvent{}, 0
	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	strict := &mftQueryReader{DiskReader: reader, cancel: cancel}
	scanner := ntfs.NewScanner(strict)
	boot, err := scanner.ParseBootSector(0)
	if err != nil {
		return err
	}
	var journal *ntfs.MFTEntry
	lastPct := -1
	err = scanner.ScanMFT(scanCtx, boot, 0, func(current, total int64) {
		if total > 0 && int(current*100/total) > lastPct {
			lastPct = int(current * 100 / total)
			fmt.Fprintf(os.Stderr, "\r[usn-list] MFT %d/%d", current, total)
		}
	}, func(e *ntfs.MFTEntry) {
		if journal == nil && e.FileName == "$UsnJrnl" {
			journal = ntfs.FindUSNJournalEntry([]*ntfs.MFTEntry{e})
		}
	})
	fmt.Fprintln(os.Stderr)
	if strict.firstErr != nil {
		return strict.firstErr
	}
	if err != nil {
		return err
	}
	if journal == nil {
		return nil
	}
	out["journalFound"] = true
	data, readErr := ntfs.ReadUSNJournalStream(reader, boot, journal, limit)
	out["scannedBytes"] = int64(len(data))
	out["limitReached"] = int64(len(data)) == limit
	if err := ctx.Err(); err != nil {
		return err
	}
	events, stats := ntfs.DeletedEvents(data)
	out["records"] = stats
	if len(events) > 0 {
		out["deletedFiles"], out["deletedCount"] = events, len(events)
	}
	if readErr != nil && len(data) > 0 {
		return fmt.Errorf("%w: %w", errPartial, readErr)
	}
	if readErr == nil && (stats.Invalid > 0 || len(stats.Unsupported) > 0) {
		return fmt.Errorf("%w: 存在截断、损坏或未知版本的 USN 记录", errPartial)
	}
	return readErr
}
