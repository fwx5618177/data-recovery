package appcore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"data-recovery/internal/storageplan"
	"data-recovery/internal/surfaceimport"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/volumeload"
	"data-recovery/internal/wish"
)

type wishWork struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type restoreReview struct {
	receipt         *storageplan.Receipt
	parts           []string
	target, binding string
}

type wishState struct {
	restore *restoreReview
	running *wishWork
	plan    *wish.Plan
	review  *targetrecovery.Review
	storage *wish.StorageReview
}

func (a *App) PlanWish(text, model string) (*wish.Plan, error) {
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	p, err := wish.Build(ctx, text, model, time.Now())
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.wishState.running != nil {
		return nil, errors.New("请等待当前助手任务结束")
	}
	a.wishState = wishState{plan: p}
	return p, nil
}

// Reuse the source lifecycle lock during registration, never hold it over
// disk IO. Shutdown and the Stop button can cancel long requests immediately.
func (a *App) beginWish(digest string, kinds ...string) (context.Context, wishState, func(), error) {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if err := a.canChangeSource(); err != nil {
		return nil, wishState{}, nil, err
	}
	a.parallelMu.Lock()
	defer a.parallelMu.Unlock()
	if a.parallelDone != nil {
		select {
		case <-a.parallelDone:
		default:
			return nil, wishState{}, nil, errors.New("多盘扫描正在进行")
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.wishState
	if s.plan == nil || digest == "" || digest != s.plan.Digest || !slices.Contains(kinds, s.plan.Kind) {
		return nil, wishState{}, nil, errors.New("计划已变化或不支持此操作，请重新预览")
	}
	if s.running != nil || a.diskDumpCancel != nil {
		return nil, wishState{}, nil, errors.New("请等待当前任务结束")
	}
	ctx, cancel := context.WithCancel(a.ctx)
	w := &wishWork{cancel, make(chan struct{})}
	a.wishState.running = w
	done := func() {
		cancel()
		a.mu.Lock()
		a.wishState.running = nil
		close(w.done)
		a.mu.Unlock()
	}
	return ctx, s, done, nil
}

func (a *App) StopWish() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if w := a.wishState.running; w != nil {
		w.cancel()
	}
}

func (a *App) shutdownWish() {
	a.mu.Lock()
	w := a.wishState.running
	a.mu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
}

func (a *App) FindWish(digest, source, output, report string) (*targetrecovery.Review, error) {
	ctx, s, done, err := a.beginWish(digest, "recover")
	if err != nil {
		return nil, err
	}
	defer done()
	a.mu.Lock()
	a.wishState.review = nil
	a.mu.Unlock()
	q, err := s.plan.Query(source)
	if err != nil {
		return nil, err
	}
	var review *targetrecovery.Review
	if report != "" {
		if source != "" || output != "" {
			return nil, errors.New("已有报告和新扫描不能同时指定")
		}
		review, err = targetrecovery.Find(ctx, report, q)
		if err == nil {
			_, err = s.plan.Query(review.Source)
		}
	} else {
		path, e := surfaceOutput(output, "wish-scan-")
		if e != nil {
			return nil, e
		}
		review, err = targetrecovery.Scan(ctx, source, path+".json", q)
	}
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.wishState.review = review
	a.mu.Unlock()
	return review, nil
}

// CheckWishContent only examines explicitly selected IDs from this review.
func (a *App) CheckWishContent(plan, approved, source string, ids, terms []string, ocr bool) (*targetrecovery.ContentReview, error) {
	ctx, s, done, err := a.beginWish(plan, "recover")
	if err != nil {
		return nil, err
	}
	defer done()
	r := s.review
	if r == nil || approved == "" || r.Digest != approved || len(ids) == 0 {
		return nil, errors.New("请先核对候选并勾选要检索的文件")
	}
	if _, err = s.plan.Query(source); err != nil {
		return nil, err
	}
	return targetrecovery.SearchContentWithOptions(ctx, r.ReportPath, r.Query, source, approved, ids, terms, targetrecovery.ContentOptions{OCR: ocr})
}

func (a *App) RecoverWish(plan, approved, source string, ids []string, parent string) (*targetrecovery.Outcome, error) {
	ctx, s, done, err := a.beginWish(plan, "recover")
	if err != nil {
		return nil, err
	}
	defer done()
	r := s.review
	if r == nil || approved == "" || r.Digest != approved || len(ids) == 0 {
		return nil, errors.New("请先核对清单并选择文件")
	}
	if _, err = s.plan.Query(source); err != nil {
		return nil, err
	}
	output, err := surfaceOutput(parent, "wish-recovery-")
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.wishState.review = nil
	a.mu.Unlock()
	return targetrecovery.Recover(ctx, r.ReportPath, r.Query, source, approved, ids, output)
}

func (a *App) InspectWish(plan string, dirs, parents []string, offers string) (*wish.StorageReview, error) {
	return a.InspectWishParts(plan, dirs, parents, offers, 3)
}

func (a *App) InspectWishParts(plan string, dirs, parents []string, offers string, required int) (*wish.StorageReview, error) {
	ctx, s, done, err := a.beginWish(plan, "storage", "archive")
	if err != nil {
		return nil, err
	}
	defer done()
	a.mu.Lock()
	a.wishState.storage = nil
	a.mu.Unlock()
	var parts []string
	if s.plan.Kind == "archive" {
		if len(parents) != 3 || offers != "" {
			return nil, errors.New("请指定三个分片父目录")
		}
		for _, p := range parents {
			if !filepath.IsAbs(p) {
				return nil, errors.New("请使用目录选择器")
			}
		}
		// Use one batch name for all destinations. Retrying a later backup
		// always creates a different child and never replaces old data.
		first, e := surfaceOutput(parents[0], "vault-")
		if e != nil {
			return nil, e
		}
		for _, p := range parents {
			parts = append(parts, filepath.Join(p, filepath.Base(first)))
		}
	} else if len(parents) != 0 {
		return nil, errors.New("目录分析不接受分片目的地")
	}
	view, err := wish.ReviewWithThreshold(ctx, dirs, s.plan.Days, offers, parts, required)
	if err != nil {
		return nil, err
	}
	if s.plan.MeasureLoad {
		view.Load = volumeload.Sample(ctx, view.Inventory.Directories)
	}
	// The UI pages through large inventories. Never round-trip nanosecond
	// timestamps or trust a file list submitted from JavaScript.
	a.mu.Lock()
	a.wishState.storage = view
	a.mu.Unlock()
	result := *view
	inv := *view.Inventory
	inv.Cold = nil
	result.Inventory = &inv
	return &result, nil
}

func (a *App) WishFiles(digest string, page int) ([]storageplan.Entry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	view := a.wishState.storage
	if view == nil || view.Inventory.Digest != digest || page < 0 || page > 2500 {
		return nil, errors.New("清单无效或已过期")
	}
	files := view.Inventory.Cold
	n := page * 100
	if n >= len(files) {
		return []storageplan.Entry{}, nil
	}
	return slices.Clone(files[n:min(n+100, len(files))]), nil
}

func (a *App) ArchiveWish(plan, approval, secret string) (*storageplan.Receipt, error) {
	ctx, s, done, err := a.beginWish(plan, "archive")
	if err != nil {
		return nil, err
	}
	defer done()
	if s.storage == nil || approval == "" || s.storage.Approval != approval {
		return nil, errors.New("未确认当前清单及三个目标目录")
	}
	a.mu.Lock()
	a.wishState.storage = nil
	a.mu.Unlock()
	password := []byte(secret)
	defer clear(password)
	return storageplan.Archive(ctx, s.storage.Inventory, s.storage.Parts, password)
}

func (a *App) VerifyWishArchive(plan string, parts []string, secret string) (*storageplan.Receipt, error) {
	ctx, _, done, err := a.beginWish(plan, "restore")
	if err != nil {
		return nil, err
	}
	defer done()
	a.mu.Lock()
	a.wishState.restore = nil
	a.mu.Unlock()
	pass := []byte(secret)
	defer clear(pass)
	receipt, err := storageplan.Verify(ctx, parts, pass)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.wishState.restore = &restoreReview{receipt: receipt, parts: slices.Clone(parts)}
	copyOfReceipt := *receipt
	copyOfReceipt.Parts = slices.Clone(receipt.Parts)
	return &copyOfReceipt, nil
}

// Choose a fresh child and bind its parent identity before the confirmation.
func (a *App) PrepareWishRestore(plan string, parts []string, parent string) (string, error) {
	_, s, done, err := a.beginWish(plan, "restore")
	if err != nil {
		return "", err
	}
	defer done()
	v := s.restore
	if v == nil || !slices.Equal(v.parts, parts) {
		return "", errors.New("请先校验本次选择的分片")
	}
	v.target, v.binding = "", ""
	out, err := surfaceOutput(parent, "wish-restore-")
	if err != nil {
		return "", err
	}
	v.target, v.binding, err = storageplan.PreviewDestination(out)
	return v.target, err
}

func (a *App) RestoreWishArchive(plan string, parts []string, destination, secret string) (string, error) {
	ctx, s, done, err := a.beginWish(plan, "restore")
	if err != nil {
		return "", err
	}
	defer done()
	v := s.restore
	if v == nil || !slices.Equal(v.parts, parts) || v.target == "" || v.target != destination {
		return "", errors.New("分片或还原位置已改变，请重新校验")
	}
	a.mu.Lock()
	a.wishState.restore = nil
	a.mu.Unlock()
	pass := []byte(secret)
	defer clear(pass)
	if _, err = storageplan.RestoreChecked(ctx, parts, pass, destination, v.receipt, v.binding); err != nil {
		return "", err
	}
	return destination, nil
}

// Pin to the digest returned at import, independent of the archive's index.
func (a *App) VerifySurfaceImport(id string) (*surfaceimport.Verification, error) {
	a.mu.Lock()
	t := a.surfaceTask
	if t == nil || t.active() || t.ID != id || t.IndexSHA256 == "" {
		a.mu.Unlock()
		return nil, errors.New("请选择本次已完成的导入记录")
	}
	dir, sha := t.root, t.IndexSHA256
	capture, receipt := t.CaptureDirectory, t.ReceiptSHA256
	a.mu.Unlock()
	if _, err := os.Lstat(dir); err != nil {
		return nil, err
	}
	if capture != "" {
		return surfaceimport.VerifyCapture(dir, sha, capture, receipt)
	}
	return surfaceimport.Verify(dir, sha)
}
