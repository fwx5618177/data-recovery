package appcore

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"data-recovery/internal/surfacebatch"
)

// Only return a summary through IPC. Large batches may contain thousands of files.
type SurfaceAuditSummary struct {
	Directory string   `json:"directory"`
	Digest    string   `json:"digest"`
	Pinned    bool     `json:"pinned"`
	FileCount int      `json:"fileCount"`
	Warnings  []string `json:"warnings"`
}

func (a *App) AuditSurfaceBatch(dir, digest string) (*SurfaceAuditSummary, error) {
	a.mu.Lock()
	if a.installing || a.auditCancel != nil || a.surfaceTask.active() {
		a.mu.Unlock()
		return nil, errors.New("检测或核验任务正在进行")
	}
	if dir == "" && a.surfaceTask != nil && a.surfaceTask.ImportTotal == 0 {
		dir = a.surfaceTask.root
	}
	if !filepath.IsAbs(dir) {
		a.mu.Unlock()
		return nil, errors.New("请选择原生检测批次目录")
	}
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	a.auditCancel = cancel
	a.mu.Unlock()
	defer func() { cancel(); a.mu.Lock(); a.auditCancel = nil; a.mu.Unlock() }()
	r, err := surfacebatch.Audit(ctx, dir, digest)
	if err != nil {
		return nil, err
	}
	return &SurfaceAuditSummary{Directory: dir, Digest: r.Digest, Pinned: r.Pinned, FileCount: len(r.Files), Warnings: r.Warnings}, nil
}
func (a *App) StopSurfaceAudit() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.auditCancel != nil {
		a.auditCancel()
	}
}
