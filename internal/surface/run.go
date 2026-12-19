package surface

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"data-recovery/internal/disk"
)

func SaveJSON(path string, v any) error {
	return WriteAtomic(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(v) })
}

func WriteAtomic(path string, write func(io.Writer) error) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".surface-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func Export(ctx context.Context, dir string, r *Result, pdf bool) error {
	if err := r.Validate(); err != nil {
		return err
	}
	r.Grade = r.Assess()
	err := SaveJSON(filepath.Join(dir, "result.json"), r)
	html := filepath.Join(dir, "report.html")
	if e := WriteAtomic(html, r.HTML); e != nil {
		return errors.Join(err, e)
	}
	if pdf && ctx.Err() == nil {
		err = errors.Join(err, PrintPDF(ctx, html, filepath.Join(dir, "report.pdf")))
	}
	return err
}

// Run creates an exclusive output directory. The full block stream stays on
// disk; progress and in-memory diagnostics have fixed upper bounds.
func Run(ctx context.Context, id, path, dir string, opt Options, pdf bool, h Hooks) (*Result, error) {
	if err := opt.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(id) == "" || strings.TrimSpace(path) == "" || strings.TrimSpace(dir) == "" {
		return nil, errors.New("需要 ID、来源及输出目录")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if !disk.IsDevicePath(path) {
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if p, e := filepath.EvalSymlinks(path); e == nil {
			path = p
		}
	}
	if err = disk.ValidateOutputPath(path, dir); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
		return nil, err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	guard, err := WatchDirectory(dir)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	active, err := ClaimDirectory(dir, true)
	if err != nil {
		return nil, err
	}
	defer active.Close()
	first := 1
	if opt.ResumeFrom != "" {
		prevLock, e := ClaimDirectory(filepath.Dir(opt.ResumeFrom), false)
		if e != nil {
			return nil, e
		}
		defer prevLock.Close()
		prev, e := readCheckpoint(opt.ResumeFrom)
		if e != nil {
			return nil, e
		}
		if prev.Source != path {
			return nil, errors.New("断点来源不一致")
		}
		if prev.Pass < 1 || prev.Pass > max(1, opt.Passes) {
			return nil, errors.New("断点轮次与本次任务不一致")
		}
		first = prev.Pass
		if prev.Status == "complete" || prev.Status == "partial" {
			first++
		}
	}
	var r *Result
	var history []Round
	for pass := first; pass <= max(opt.Passes, 1); pass++ {
		if err = guard.Check(); err != nil {
			return r, err
		}
		if pass > first {
			if err = ctx.Err(); err != nil {
				return r, err
			}
			opt.ResumeFrom = ""
			if r.IsDevice && opt.DeviceID == "" {
				if r.Before == nil || !disk.ValidSerial(r.Before.Serial) {
					return r, errors.New("多轮检测需要可核对的设备序列号")
				}
				opt.Serial = r.Before.Serial
			}
		}
		current := &Result{Schema: Schema, ID: id, Source: path, IsDevice: disk.IsDevicePath(path), Platform: runtime.GOOS + "/" + runtime.GOARCH, Options: opt, Started: time.Now(), Status: "running", Pass: pass, History: history}
		if r != nil {
			current.Fingerprint = r.Fingerprint
		}
		r = current
		roundErr := runRound(ctx, dir, r, h, guard)
		if err = guard.Check(); err != nil {
			return r, err
		}
		if opt.Passes > 1 {
			roundErr = errors.Join(roundErr, SaveJSON(filepath.Join(dir, fmt.Sprintf("pass-%02d.json", pass)), r))
		}
		if roundErr != nil || r.Status == "cancelled" || r.Status == "failed" || r.Risk() || r.Errors > 0 || pass == opt.Passes {
			err = roundErr
			break
		}
		history = append(r.History, r.Round())
	}
	if r == nil {
		return nil, errors.New("缺少读测结果")
	}
	return r, errors.Join(err, Export(ctx, dir, r, pdf))
}

func runRound(ctx context.Context, dir string, r *Result, h Hooks, guard *Directory) error {
	prefix := ""
	if r.Pass > 1 {
		prefix = fmt.Sprintf("pass-%02d-", r.Pass)
	}
	open := func(name string) (*os.File, error) {
		return os.OpenFile(filepath.Join(dir, prefix+name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	}
	blocks, err := open("blocks.jsonl")
	if err != nil {
		return err
	}
	anomalies, err := open("anomalies.jsonl")
	if err != nil {
		_ = blocks.Close()
		return err
	}
	buf := bufio.NewWriterSize(blocks, 256<<10)
	blockEnc, aEnc := json.NewEncoder(buf), json.NewEncoder(anomalies)
	progress := func(r *Result) error {
		if err := guard.Check(); err != nil {
			return err
		}
		if err := buf.Flush(); err != nil {
			return err
		}
		// Never checkpoint past data that has not reached the log files.
		if err := errors.Join(blocks.Sync(), anomalies.Sync()); err != nil {
			return err
		}
		if err := SaveJSON(filepath.Join(dir, "progress.json"), r); err != nil {
			return err
		}
		if h.Progress != nil {
			return h.Progress(r)
		}
		return nil
	}
	r.execute(ctx, Hooks{
		Progress:   progress,
		Wait:       h.Wait,
		CheckImage: h.CheckImage,
		Block: func(a Anomaly) error {
			if err := blockEnc.Encode(a); err != nil {
				return err
			}
			if h.Block != nil {
				return h.Block(a)
			}
			return nil
		},
		Anomaly: func(a Anomaly) error {
			if err := aEnc.Encode(a); err != nil {
				return err
			}
			if h.Anomaly != nil {
				return h.Anomaly(a)
			}
			return nil
		},
	})
	return errors.Join(progress(r), blocks.Close(), anomalies.Close())
}
