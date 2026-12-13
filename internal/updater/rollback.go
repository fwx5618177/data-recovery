package updater

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"time"
)

func rollbackAllowed(product, version, channel string) bool {
	var state highWater
	if !validChannel(channel) {
		return false
	}
	if err := readRecord(product, "policy-"+channel+".json", &state); err != nil && !os.IsNotExist(err) {
		return false
	}
	if slices.Contains(state.Revoked, version) {
		return false
	}
	if state.MinimumVersion != "" {
		cmp, e := CompareRelease(version, state.MinimumVersion)
		if e != nil || cmp < 0 {
			return false
		}
	}
	return true
}

// A manually installed build has no signed cache yet. Only the immediate
// predecessor of a successful update can be recovered from a release tag.
// The user cannot supply a different release, URL, file name or key.
func (c Client) predecessor(s installation) (version, channel string) {
	v := s.Last.PreviousVersion
	cmp, err := CompareRelease(v, Version)
	if err != nil || cmp >= 0 || s.Last.Status != "installed" || s.Last.Version != Version || s.Current == nil || s.Current.Version != Version || s.Previous != nil || !safeName.MatchString(c.Owner) || !safeName.MatchString(c.Repo) {
		return "", ""
	}
	ch := "stable"
	if strings.Contains(v, "-canary.") {
		ch = "canary"
	} else if strings.Contains(v, "-") {
		ch = "beta"
	}
	if !rollbackAllowed(c.Product, v, ch) {
		return "", ""
	}
	return v, ch
}

func (c Client) Status() (*UpdateStatus, error) {
	s, e := Status(c.Product)
	if e != nil {
		return nil, e
	}
	if !s.RollbackAvailable && s.LastInstall != nil {
		state, err := getInstallation(c.Product)
		if err != nil {
			return nil, err
		}
		s.RollbackDownload, _ = c.predecessor(state)
		s.RollbackAvailable = s.RollbackDownload != ""
	}
	return s, nil
}

func (c Client) recoverPredecessor(ctx context.Context, state installation) error {
	version, channel := c.predecessor(state)
	if version == "" {
		return errors.New("没有可回退的已签名上一版本")
	}
	// Refresh revocations before downloading an out-of-band historical release.
	settings, e := Settings(c.Product)
	if e != nil {
		return e
	}
	if settings.Channel != channel {
		return errors.New("请先切换到上一版本所属的更新渠道")
	}
	live, e := c.inspect(ctx)
	if e != nil {
		return e
	}
	if live.manifest.Paused || live.Reason == "denied" || !rollbackAllowed(c.Product, version, channel) {
		return ErrPolicyChanged
	}
	body, sig, _, e := c.githubRelease(ctx, version, channel)
	if e != nil {
		return e
	}
	m, e := signedRelease(body, sig, false, false, time.Now())
	if e != nil {
		return e
	}
	if m.Version != version || m.Channel != channel || m.Paused || slices.Contains(m.Revoked, version) {
		return ErrPolicyChanged
	}
	asset, e := releaseTarget(m, c.Product)
	if e != nil {
		return e
	}
	o := &offer{CheckResult: CheckResult{LatestVersion: version, Channel: channel}, manifest: m, asset: asset, raw: string(body), signature: sig}
	previous, e := c.cachePackage(ctx, o, nil, true)
	if e != nil {
		return e
	}
	if e = verifyChoice(*previous, true); e != nil {
		return e
	}
	state.Previous = previous
	return writeRecord(c.Product, stateName, &state)
}

func (c Client) Rollback(ctx context.Context) error {
	unlock, e := lockUpdate(c.Product, "client.lock")
	if e != nil {
		return e
	}
	defer unlock()
	state, e := getInstallation(c.Product)
	if e != nil {
		return e
	}
	if state.Previous == nil {
		if e = c.recoverPredecessor(ctx, state); e != nil {
			return e
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return StartRollback(c.Product)
}
