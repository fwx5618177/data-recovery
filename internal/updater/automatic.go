package updater

import (
	"context"
	"errors"
	"os"
	"time"
)

// StagedInfo is safe to show in a renderer or CLI response. Keep paths,
// signatures, other installations' targeting lists and tickets private.
type StagedInfo struct {
	Version  string `json:"version"`
	Channel  string `json:"channel"`
	Required bool   `json:"required"`
	Rollback bool   `json:"rollback"`
}

func Staged(product string) (*StagedInfo, error) {
	p, err := LoadPendingFor(product)
	if err != nil || p == nil {
		return nil, err
	}
	if err = VerifyHistorical(*p); err != nil {
		return nil, err
	}
	m, err := signedRelease([]byte(p.Manifest), p.Signature, ControlURL != "", true, time.Now())
	if err != nil || m.Version != p.Version || m.Channel != p.Channel {
		return nil, errManifest
	}
	id, err := installationID(product)
	if err != nil {
		return nil, err
	}
	_, required, rollback, _ := decision(m, Version, id)
	return &StagedInfo{p.Version, p.Channel, required, rollback}, nil
}

// Skip a declined version on subsequent automatic checks. Explicit checks
// still expose it. A mandatory policy overrides dismissal, never a crash.
func Decline(product, version string) error {
	unlock, e := lockUpdate(product, "client.lock")
	if e != nil {
		return e
	}
	defer unlock()
	p, e := LoadPendingFor(product)
	if e != nil {
		return ClearPendingFor(product)
	}
	if p != nil && version == "" {
		version = p.Version
	}
	if version != "" {
		if !versionPattern.MatchString(version) {
			return errManifest
		}
		if e = writeRecord(product, "declined.json", version); e != nil {
			return e
		}
	}
	return ClearPendingFor(product)
}

var retryDelays = [...]time.Duration{5 * time.Minute, 30 * time.Minute}

func AutomaticAllowed(product, version string, required bool) bool {
	return automaticBlock(product, version, required) == ""
}

// Only interrupted or pre-activation failures may be retried. A failed
// health probe, failed rollback or corrupt state always requires review.
func automaticBlock(product, version string, required bool) string {
	state, err := getInstallation(product)
	if err != nil {
		return "suppressed"
	}
	last := state.Last
	if last.Version == version && last.Status != "installed" {
		if (last.Status != "failed" && last.Status != "installing") || last.PreviousVersion != Version ||
			state.Retries < 0 || state.Retries >= len(retryDelays) {
			return "suppressed"
		}
		when, err := time.Parse(time.RFC3339Nano, last.Time)
		if err != nil {
			return "suppressed"
		}
		if time.Since(when) < retryDelays[state.Retries] || launchGuard(product) != nil {
			return "retry_wait"
		}
	}
	// Don't immediately undo an explicit rollback.
	if last.Status == "installed" && last.Version == Version && last.PreviousVersion == version && !required {
		return "suppressed"
	}
	var skip string
	err = readRecord(product, "declined.json", &skip)
	if os.IsNotExist(err) || err == nil && (required || skip != version) {
		return ""
	}
	return "suppressed"
}

// StageAutomatic re-reads user settings and eligibility under the same lock
// as the transfer, so a background poll cannot override a subsequent opt-out.
func (c Client) StageAutomatic(ctx context.Context, version string, progress func(DownloadProgress)) (*Pending, error) {
	return c.stageVersion(ctx, version, progress, true)
}

func (c Client) ApplyAutomatic(ctx context.Context, idle bool) error {
	return c.apply(ctx, true, idle)
}

func (c Client) DiscardStale(r *CheckResult) (bool, error) {
	unlock, e := lockUpdate(c.Product, "client.lock")
	if e != nil {
		return false, e
	}
	defer unlock()
	p, e := LoadPendingFor(c.Product)
	if errors.Is(e, errPayload) || errors.Is(e, errInvalidUpdate) {
		return true, ClearPendingFor(c.Product)
	}
	if e != nil || p == nil {
		return false, e
	}
	m, e := ParseManifest([]byte(p.Manifest))
	if e != nil {
		return false, e
	}
	if p.Channel != r.Channel || m.Sequence > r.Sequence {
		return false, ErrPolicyChanged
	}
	if (r.HasUpdate || r.Reason == "retry_wait") && p.Version == r.LatestVersion && len(r.Assets) == 1 && p.AssetName == r.Assets[0].Name {
		return false, nil
	}
	return true, ClearPendingFor(c.Product)
}

func (c Client) AutomaticCheck(ctx context.Context) (*CheckResult, error) {
	prefs, e := Settings(c.Product)
	if e != nil {
		return nil, e
	}
	if !prefs.Automatic() {
		return nil, ErrNoUpdate
	}
	if err := c.Flush(ctx); err != nil && !errors.Is(err, context.Canceled) {
		auditLog("event_deferred", "product", c.Product)
	}
	r, e := c.Check(ctx)
	if e != nil {
		return nil, e
	}
	if r.HasUpdate {
		if reason := automaticBlock(c.Product, r.LatestVersion, r.Required); reason != "" {
			r.HasUpdate = false
			r.Reason = reason
			if reason != "retry_wait" {
				r.Assets = []Asset{}
			}
		}
	}
	return r, nil
}

// Poll is a single scheduler tick. A task runner may invoke this frequently
// without making an HTTP request before the configured interval elapses.
func (c Client) Poll(ctx context.Context, now time.Time) (*CheckResult, error) {
	unlock, e := lockUpdate(c.Product, "poll.lock")
	if e != nil {
		return nil, e
	}
	defer unlock()
	p, e := Settings(c.Product)
	if e != nil || !p.Automatic() {
		return nil, e
	}
	var last time.Time
	record := "poll-" + p.Channel + ".json"
	if e = readRecord(c.Product, record, &last); e != nil && !os.IsNotExist(e) {
		return nil, e
	}
	if !last.After(now) && now.Sub(last) < time.Duration(p.IntervalMinutes)*time.Minute {
		return nil, c.Flush(ctx)
	}
	r, e := c.AutomaticCheck(ctx)
	if e != nil {
		return nil, e
	}
	return r, writeRecord(c.Product, record, now.UTC())
}
