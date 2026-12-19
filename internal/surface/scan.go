// Package surface measures one sequential, read-only pass over an explicitly
// selected device or image. It never substitutes zeros or retries a failed read.
package surface

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"data-recovery/internal/disk"
)

const Schema = "data-recovery.surface/v1"

type Options struct {
	Mode          string        `json:"mode,omitempty"`
	ResumeFrom    string        `json:"resumeFrom,omitempty"`
	Passes        int           `json:"passes,omitempty"`
	Policy        Policy        `json:"policy,omitempty"`
	SmartInterval time.Duration `json:"smartIntervalNs,omitempty"`
	RequireSmart  bool          `json:"requireSmart,omitempty"`
	BlockBytes    int64         `json:"blockBytes"`
	LimitBytes    int64         `json:"limitBytes"`
	Timeout       time.Duration `json:"timeoutNs"`
	MaxErrors     int64         `json:"maxErrors"`
	Serial        string        `json:"expectedSerial,omitempty"`
	DeviceID      string        `json:"expectedDeviceId,omitempty"`
}

// ExpectedFingerprint distinguishes a Windows hardware ID from a serial.
// A disk without a serial can be read, but cannot receive a passing grade.
func (o Options) ExpectedFingerprint() string {
	if o.Serial == "" && o.DeviceID != "" {
		return "win:" + o.DeviceID
	}
	return o.Serial
}

func (o Options) Validate() error {
	if o.DeviceID != "" && !disk.ValidDeviceID(o.DeviceID) {
		return errors.New("设备硬件标识无效")
	}
	switch o.Mode {
	case "", "full", "quick", "deep", "random":
	default:
		return errors.New("模式必须为 full、quick、deep 或 random")
	}
	if o.Passes < 0 || o.Passes > 5 || o.SmartInterval < 0 || o.SmartInterval > 0 && o.SmartInterval < time.Second {
		return errors.New("最多 5 轮，SMART 间隔至少 1 秒")
	}
	if o.Serial != "" && !disk.ValidSerial(o.Serial) {
		return errors.New("设备序列号无效，不能使用占位值")
	}
	if err := o.Policy.Validate(); err != nil {
		return err
	}
	if o.BlockBytes < 4096 || o.BlockBytes > 16<<20 || o.BlockBytes%4096 != 0 || o.LimitBytes < 0 || o.Timeout <= 0 || o.MaxErrors <= 0 {
		return errors.New("块大小必须为 4–16384 KiB 的 4 KiB 倍数，范围非负，超时及错误上限必须为正")
	}
	return nil
}

type Segment struct {
	Offset    int64         `json:"offset"`
	ReadBytes int64         `json:"readBytes"`
	Duration  time.Duration `json:"durationNs"`
}

func (s Segment) Speed() float64 {
	if s.Duration <= 0 {
		return 0
	}
	return float64(s.ReadBytes) / s.Duration.Seconds() / 1e6
}

type Anomaly struct {
	Offset    int64         `json:"offset"`
	Requested int64         `json:"requested"`
	ReadBytes int64         `json:"readBytes"`
	Latency   time.Duration `json:"latencyNs"`
	Error     string        `json:"error,omitempty"`
}

type Result struct {
	Grade       *Assessment       `json:"grade,omitempty"`
	Map         []int             `json:"map,omitempty"`
	Latest      *disk.SmartHealth `json:"smartLatest,omitempty"`
	PeakTemp    int               `json:"peakTemp,omitempty"`
	Alerts      []Anomaly         `json:"alerts,omitempty"`
	Retests     []Anomaly         `json:"retests,omitempty"`
	Pass        int               `json:"pass,omitempty"`
	History     []Round           `json:"history,omitempty"`
	Fingerprint string            `json:"fingerprint,omitempty"`
	Schema      string            `json:"schema"`
	ID          string            `json:"id"`
	Source      string            `json:"source"`
	IsDevice    bool              `json:"isDevice"`
	Platform    string            `json:"platform"`
	Options     Options           `json:"options"`
	Started     time.Time         `json:"started"`
	Finished    time.Time         `json:"finished"`
	Status      string            `json:"status"`
	Error       string            `json:"error,omitempty"`
	Before      *disk.SmartHealth `json:"smartBefore,omitempty"`
	After       *disk.SmartHealth `json:"smartAfter,omitempty"`
	Size        int64             `json:"sizeBytes"`
	Sector      int               `json:"readerSectorBytes"`
	Planned     int64             `json:"plannedBytes"`
	Attempted   int64             `json:"attemptedBytes"`
	Read        int64             `json:"readBytes"`
	Blocks      int64             `json:"blocks"`
	Errors      int64             `json:"errorBlocks"`
	Bins        [5]int64          `json:"latencyLt25Lt100Lt250Lt1000Ge1000Ms"`
	Duration    time.Duration     `json:"readDurationNs"`
	Segments    []Segment         `json:"segments"`
}

type Hooks struct {
	CheckImage func(*os.File, os.FileInfo) error
	Wait       func(context.Context) bool
	Block      func(Anomaly) error

	Progress func(*Result) error
	Anomaly  func(Anomaly) error
}

func (r *Result) FullRead() bool {
	return r.Status == "complete" && r.Size > 0 && r.Read == r.Size && r.Planned == r.Size && r.Errors == 0
}

func (r *Result) Risk() bool {
	return (r.Latest != nil && r.Latest.HasCriticalIssue()) || (r.Before != nil && r.Before.HasCriticalIssue()) || (r.After != nil && r.After.HasCriticalIssue())
}

// Smart queries only the named device. Some native ioctls cannot be interrupted.
func Smart(ctx context.Context, path string) *disk.SmartHealth {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	ch := make(chan *disk.SmartHealth, 1)
	go func() { h, _ := disk.QueryDetailedSmart(ctx, path); ch <- h }()
	select {
	case h := <-ch:
		return h
	case <-ctx.Done():
		return &disk.SmartHealth{Source: "unavailable", Notes: ctx.Err().Error()}
	}
}

func Scan(ctx context.Context, id, path string, opt Options, h Hooks) *Result {
	r := &Result{Schema: Schema, ID: id, Source: path, IsDevice: disk.IsDevicePath(path), Platform: runtime.GOOS + "/" + runtime.GOARCH, Options: opt, Started: time.Now(), Status: "running"}
	return r.execute(ctx, h)
}

func (r *Result) execute(ctx context.Context, h Hooks) *Result {
	err := r.run(ctx, h)
	r.Finished = time.Now()
	switch {
	case errors.Is(err, context.Canceled):
		r.Status = "cancelled"
	case err != nil:
		r.Status = "failed"
	case r.Errors > 0:
		r.Status = "read_errors"
	case r.Planned < r.Size:
		r.Status = "partial"
	default:
		r.Status = "complete"
	}
	if err != nil {
		r.Error = err.Error()
	}
	r.Grade = r.Assess()
	return r
}

func (r *Result) reader(h Hooks) disk.DiskReader {
	if h.CheckImage != nil {
		return disk.NewCheckedImageReader(r.Source, h.CheckImage)
	}
	return disk.NewReader(r.Source)
}

func (r *Result) run(ctx context.Context, h Hooks) error {
	if h.CheckImage != nil && r.IsDevice {
		return errors.New("授权镜像路径变成了设备")
	}
	if !r.IsDevice {
		if r.Options.DeviceID != "" {
			return errors.New("镜像不能指定设备硬件标识")
		}
		fi, err := os.Stat(r.Source)
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return errors.New("镜像必须为普通文件")
		}
	}
	if err := r.Options.Validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.IsDevice {
		r.Before = Smart(ctx, r.Source)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if serial := r.Options.Serial; serial != "" && (r.Before == nil || r.Before.Serial != serial) {
		return errors.New("设备序列号不可用或不匹配，未执行读测")
	}
	if r.Before != nil && r.Before.Source == "identity-conflict" {
		return errors.New(r.Before.Notes)
	}
	if err := r.checkHealth(r.Before); err != nil {
		return err
	}

	d := r.reader(h)
	if err := disk.OpenWithTimeout(d, r.Options.Timeout); err != nil {
		return err
	}
	if id := r.Options.DeviceID; id != "" {
		reader, ok := d.(interface{ MatchesDeviceID(string) bool })
		if !ok || !reader.MatchesDeviceID(id) {
			_ = d.Close()
			return errors.New("无法确认打开的设备与所选硬盘一致，未执行读测。请刷新设备后重试")
		}
	}
	size, err := d.Size()
	r.Size, r.Sector = max(size, 0), d.SectorSize()
	if err != nil || size <= 0 || r.Sector <= 0 {
		_ = d.Close()
		return fmt.Errorf("无法确认容量或扇区大小 (%d, %d): %v", size, r.Sector, err)
	}
	r.Planned = r.Options.planned(size)
	if r.IsDevice && (r.Planned%int64(r.Sector) != 0 || r.Options.BlockBytes%int64(r.Sector) != 0) {
		_ = d.Close()
		return errors.New("设备读测范围及块大小必须按扇区对齐")
	}
	if err := r.prepare(d); err != nil {
		_ = d.Close()
		return err
	}
	err = r.measure(ctx, d, h)
	if r.IsDevice {
		// Preserve post-scan evidence even on timeout/error/cancellation.
		r.After = Smart(context.WithoutCancel(ctx), r.Source)
		err = errors.Join(err, r.checkHealth(r.After))
	} else if err == nil {
		err = r.verifyImage(h)
	}
	return errors.Join(err, ctx.Err())
}

type readRequest struct{ off, size int64 }
type readResult struct {
	n       int
	err     error
	elapsed time.Duration
}

// One worker owns both the handle and a single reusable block, even on timeout.
// Returning from a timed out read never starts a second read on the same drive.
func (r *Result) measure(ctx context.Context, d disk.DiskReader, h Hooks) error {
	requests := make(chan readRequest)
	done := make(chan readResult, 1)
	closed := make(chan error, 1)
	block := r.Options.BlockBytes
	go func() {
		buf := make([]byte, block)
		for req := range requests {
			start := time.Now()
			n, err := d.ReadAt(buf[:req.size], req.off)
			done <- readResult{n, err, time.Since(start)}
		}
		closed <- d.Close()
	}()
	finished := false
	defer func() {
		if !finished {
			close(requests)
			if c, ok := d.(disk.Canceller); ok {
				go func() { _ = c.Cancel() }()
			}
		}
	}()
	timer := time.NewTimer(r.Options.Timeout)
	defer timer.Stop()
	perSegment := ((r.Planned-1)/block)/48 + 1
	read := func(req readRequest) (readResult, error) {
		if err := ctx.Err(); err != nil {
			return readResult{}, err
		}
		select {
		case requests <- req:
		case <-ctx.Done():
			return readResult{}, ctx.Err()
		}
		timer.Reset(r.Options.Timeout)
		var v readResult
		select {
		case <-ctx.Done():
			return readResult{}, ctx.Err()
		case <-timer.C:
			v = readResult{0, context.DeadlineExceeded, r.Options.Timeout}
		case v = <-done:
		}
		if v.n < 0 || int64(v.n) > req.size {
			return readResult{}, errors.New("读取器返回非法长度")
		}
		if int64(v.n) != req.size && v.err == nil {
			v.err = io.ErrUnexpectedEOF
		}
		if int64(v.n) == req.size && v.err == io.EOF {
			v.err = nil
		}

		return v, nil
	}
	interval := r.Options.SmartInterval
	if interval == 0 {
		interval = time.Minute
	}
	nextHealth := time.Now().Add(interval)
	monitor := func() error {
		if h.Wait != nil && !h.Wait(ctx) {
			return context.Canceled
		}
		if r.IsDevice && !time.Now().Before(nextHealth) {
			r.Latest = Smart(ctx, r.Source)
			nextHealth = time.Now().Add(interval)
			return r.checkHealth(r.Latest)
		}
		return nil
	}
	next := time.Time{}
	for r.Attempted < r.Planned {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := monitor(); err != nil {
			return err
		}
		if h.Progress != nil && !time.Now().Before(next) {
			if err := h.Progress(r); err != nil {
				return err
			}
			next = time.Now().Add(2 * time.Second)
		}
		req := readRequest{r.Attempted, min(block, r.Planned-r.Attempted)}
		if r.Options.Mode == "random" {
			req.off = randomIndex(r.Blocks, r.Planned/block) * block
		}
		v, err := read(req)
		if err != nil {
			return err
		}
		if r.Blocks%perSegment == 0 {
			r.Segments = append(r.Segments, Segment{Offset: r.Attempted})
		}
		seg := &r.Segments[len(r.Segments)-1]
		seg.ReadBytes += int64(v.n)
		seg.Duration += v.elapsed
		r.Duration += v.elapsed
		r.Blocks++
		r.Read += int64(v.n)
		r.Attempted += req.size
		a := Anomaly{Offset: req.off, Requested: req.size, ReadBytes: int64(v.n), Latency: v.elapsed}
		if v.err != nil {
			a.Error = v.err.Error()
			r.Errors++
		} else {
			r.Bins[bin(v.elapsed)]++
		}
		r.mapBlock(a)
		if h.Block != nil {
			if err := h.Block(a); err != nil {
				return err
			}
		}
		if h.Anomaly != nil && (v.err != nil || v.elapsed >= time.Second) {
			if err := h.Anomaly(a); err != nil {
				return err
			}
		}
		// Flush error records and counters together before dispatching another
		// read. A crash must not silently turn an observed error into a retry.
		if v.err != nil && h.Progress != nil {
			if err := h.Progress(r); err != nil {
				return err
			}
			next = time.Now().Add(2 * time.Second)
		}
		if v.err != nil && (errors.Is(v.err, context.DeadlineExceeded) || disk.IsReaderUnavailable(v.err) || r.Errors >= r.Options.MaxErrors) {
			return fmt.Errorf("偏移 %d 处停止读取: %w", req.off, v.err)
		}
	}
	// Deep mode alone rechecks a bounded number of affected regions.
	// The first pass and its error counts are never overwritten by a retry.
	if r.Options.Mode == "deep" {
		step := min(block, max(int64(r.Sector), 64<<10))
		// Resume after the last committed sub-read, even when all main reads
		// finished before the interruption.
		prior := r.Retests
		cursor := 0
		for _, alert := range r.Alerts {
			for off, end := alert.Offset, alert.Offset+alert.Requested; off < end && (cursor < len(prior) || len(r.Retests) < 512); off += step {
				req := readRequest{off, min(end-off, step)}
				if cursor < len(prior) {
					saved := prior[cursor]
					if saved.Offset != off || saved.Requested != req.size || saved.ReadBytes != req.size || saved.Error != "" {
						return errors.New("异常区域复测断点不一致")
					}
					cursor++
					continue
				}
				if err := monitor(); err != nil {
					return err
				}
				if h.Progress != nil && !time.Now().Before(next) {
					if err := h.Progress(r); err != nil {
						return err
					}
					next = time.Now().Add(2 * time.Second)
				}
				v, err := read(req)
				if err != nil {
					return err
				}
				a := Anomaly{Offset: off, Requested: req.size, ReadBytes: int64(v.n), Latency: v.elapsed}
				if v.err != nil {
					a.Error = v.err.Error()
				}
				r.Retests = append(r.Retests, a)
				if v.err != nil {
					failure := fmt.Errorf("精细复测 @%d: %w", off, v.err)
					if h.Progress != nil {
						return errors.Join(failure, h.Progress(r))
					}
					return failure
				}
			}
		}
		if cursor != len(prior) {
			return errors.New("复测断点包含多余记录")
		}
	}
	finished = true
	close(requests)
	return <-closed
}

func bin(elapsed time.Duration) int {
	for i, ms := range [...]time.Duration{25, 100, 250, 1000} {
		if elapsed < ms*time.Millisecond {
			return i
		}
	}
	return 4
}
