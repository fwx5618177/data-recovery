package appcore

import (
	"context"
	"os"

	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

// LocalTools gives one CLI request an isolated, synchronous engine. No
// Wails startup, automatic updates, file log, or last-session persistence.
// Keep the CLI's allowlist explicit. Do not dispatch by exported method name.
type LocalTools struct {
	*App
}

func NewLocalTools(ctx context.Context) LocalTools {
	a := NewApp()
	a.ctx, a.headless, a.engine = ctx, true, recovery.NewEngine()
	return LocalTools{a}
}
func (l LocalTools) Close() { l.engine.Shutdown() }
func (l LocalTools) GetScanResults() *types.ScanResult {
	if l.localResult != nil {
		return l.localResult
	}
	return l.engine.Results()
}
func (l LocalTools) IndexDirectory(dir, origin string) error {
	l.localResult = nil
	return l.engine.ScanLocalDirectory(l.ctx, dir, origin, nil)
}

func (l LocalTools) ValidateRecoveryTarget(dir string) error {
	return l.engine.ValidateRecoveryTarget(dir)
}

func (l LocalTools) RecoverSelected(ctx context.Context, ids []string, root *os.Root) (*recovery.RecoveryResult, error) {
	return l.engine.RecoverInto(ctx, ids, root)
}
