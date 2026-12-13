package updatecontrol

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"data-recovery/internal/updater"
)

// Rollout and rate thresholds are whole percentages. Advancement and
// rollback require explicit enablement. A failed safety gate always stops.
type Policy struct {
	Step           int  `json:"step"`
	ObserveMinutes int  `json:"observeMinutes"`
	MinReports     int  `json:"minReports"`
	PromoteBelow   int  `json:"promoteBelow"`
	StopAt         int  `json:"stopAt"`
	Critical       int  `json:"critical"`
	AutoRollback   bool `json:"autoRollback"`
}

func DefaultPolicy() Policy {
	return Policy{ObserveMinutes: 60, MinReports: 100, PromoteBelow: 2, StopAt: 10, Critical: 5}
}

func (p Policy) validate() error {
	if p.Step < 0 || p.Step > 100 || p.MinReports < 20 || p.MinReports > 1_000_000 ||
		p.ObserveMinutes < 1 || p.ObserveMinutes > 43200 || p.PromoteBelow < 1 ||
		p.PromoteBelow >= p.StopAt || p.StopAt > 100 || p.Critical < 3 || p.Critical > p.MinReports {
		return errors.New("invalid rollout policy")
	}
	return nil
}

type Metrics struct {
	Reports        int64   `json:"reports"`
	Installed      int64   `json:"installed"`
	Failed         int64   `json:"failed"`
	RolledBack     int64   `json:"rolledBack"`
	Crashed        int64   `json:"crashed"`
	DownloadFailed int64   `json:"downloadFailed"`
	FailurePercent float64 `json:"failurePercent"`
}

func (m *Metrics) record(status string) error {
	switch status {
	case "installed":
		m.Installed++
	case "failed":
		m.Failed++
	case "rolled_back":
		m.RolledBack++
	case "crashed":
		m.Crashed++
	case "download_failed":
		m.DownloadFailed++
	default:
		return errors.New("invalid status")
	}
	m.Reports++
	m.FailurePercent = 100 * float64(m.Reports-m.Installed) / float64(m.Reports)
	return nil
}

type Summary struct {
	Channel        string              `json:"channel"`
	Version        string              `json:"version"`
	Sequence       int64               `json:"sequence"`
	Since          time.Time           `json:"since"`
	Action         string              `json:"action"`
	Rollout        int                 `json:"rollout"`
	Paused         bool                `json:"paused"`
	Total          Metrics             `json:"total"`
	MinimumVersion string              `json:"minimumVersion,omitempty"`
	AllowCount     int                 `json:"allowCount"`
	DenyCount      int                 `json:"denyCount"`
	Products       map[string]*Metrics `json:"products"`
}

type State struct {
	Summary
	Policy         Policy   `json:"policy"`
	KnownGood      string   `json:"knownGood,omitempty"`
	Highest        string   `json:"highest"`
	SourceSequence int64    `json:"sourceSequence"`
	Revoked        []string `json:"revoked,omitempty"`
}

func verifyRelease(key ed25519.PublicKey, raw, sig []byte, now time.Time) (updater.Manifest, error) {
	if len(raw) > 1<<20 || !ed25519.Verify(key, raw, sig) {
		return updater.Manifest{}, errors.New("invalid offline release signature")
	}
	m, err := updater.ParseManifest(raw)
	if err != nil || m.Release != "" || m.ReleaseSignature != "" || m.Paused || slices.Contains(m.Revoked, m.Version) ||
		updater.ValidateManifest(m, now) != nil {
		return updater.Manifest{}, errors.New("invalid, expired or inactive offline release")
	}
	return m, nil
}

// Re-check the offline signature on every lease, even after restart or rollback.
// Never allow a network client to submit signing material or pick an asset URL.
func (s *Store) manifest(tx *sql.Tx, c State, now time.Time) (updater.Manifest, []byte, error) {
	var raw, sig []byte
	var m updater.Manifest
	err := tx.QueryRow("SELECT body,signature FROM releases WHERE channel=? AND version=?", c.Channel, c.Version).Scan(&raw, &sig)
	if err != nil {
		return m, nil, err
	}
	m, err = verifyRelease(s.release, raw, sig, now)
	if err != nil || m.Version != c.Version || m.Channel != c.Channel || !c.Paused && slices.Contains(c.Revoked, c.Version) {
		return m, nil, errors.New("signed source unavailable")
	}
	var rules []byte
	err = tx.QueryRow("SELECT rules FROM targeting WHERE channel=? AND version=?", c.Channel, c.Version).Scan(&rules)
	if err == nil {
		target, err := parseTargets(rules)
		if err != nil {
			return m, nil, err
		}
		m.MinimumVersion, m.Allow, m.Deny = target.MinimumVersion, target.Allow, target.Deny
	} else if !errors.Is(err, sql.ErrNoRows) {
		return m, nil, err
	}
	m.Release = string(raw)
	m.ReleaseSignature = base64.StdEncoding.EncodeToString(sig)
	m.Sequence, m.Paused, m.Rollout = c.Sequence, c.Paused, c.Rollout
	m.Revoked = c.Revoked
	m.PublishedAt = now.UTC().Truncate(time.Second)
	if expiry := m.PublishedAt.Add(24 * time.Hour); m.ExpiresAt.After(expiry) {
		m.ExpiresAt = expiry
	}
	if err := updater.ValidateManifest(m, now); err != nil {
		return m, nil, err
	}
	body, err := json.Marshal(m)
	if err != nil || len(body) > 1<<20 {
		return m, nil, errors.New("online envelope exceeds 1 MiB")
	}
	return m, body, nil
}

func revoke(c *State, version string) {
	if !slices.Contains(c.Revoked, version) {
		c.Revoked = append(c.Revoked, version)
	}
	if c.KnownGood == version {
		c.KnownGood = ""
	}
}

// One revision per decision. Counters are moved to history so samples from
// yesterday's cohort cannot immediately advance the next stage.
func (s *Store) transition(tx *sql.Tx, prev, next State, action string, now time.Time) error {
	if prev.Sequence == math.MaxInt64 {
		return errors.New("sequence exhausted")
	}
	next.Sequence = max(prev.Sequence+1, next.SourceSequence)
	next.Since, next.Action = now.UTC(), action
	next.Total = Metrics{}
	next.Products = map[string]*Metrics{}
	m, _, err := s.manifest(tx, next, now)
	if err != nil {
		return err
	}
	next.MinimumVersion, next.AllowCount, next.DenyCount = m.MinimumVersion, len(m.Allow), len(m.Deny)
	for _, a := range m.Assets {
		next.Products[a.Product] = new(Metrics)
	}
	if err := archive(tx, prev); err != nil {
		return err
	}
	return save(tx, next)
}

func (s *Store) Publish(ctx context.Context, channel string, raw, sig []byte, rollout int, p Policy) error {
	if err := p.validate(); err != nil {
		return err
	}
	if !channelOK(channel) || rollout < 0 || rollout > 100 {
		return errors.New("invalid channel or percentage")
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		now := s.now()
		m, err := verifyRelease(s.release, raw, sig, now)
		if err != nil {
			return err
		}
		if m.Channel != channel {
			return errors.New("channel does not match offline release")
		}
		prev, err := stateFor(tx, channel)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if prev.Sequence != 0 {
			order, err := updater.CompareRelease(m.Version, prev.Highest)
			if err != nil || order <= 0 || m.Sequence <= prev.SourceSequence || slices.Contains(prev.Revoked, m.Version) {
				return errors.New("release must have a new version and increasing source sequence")
			}
		}
		next := prev
		next.Channel, next.Version, next.Highest = channel, m.Version, m.Version
		next.SourceSequence, next.Policy, next.Rollout, next.Paused = m.Sequence, p, rollout, false
		for _, v := range m.Revoked {
			revoke(&next, v)
		}
		_, err = tx.Exec("INSERT INTO releases VALUES(?,?,?,?)", channel, m.Version, raw, sig)
		if err != nil {
			return err
		}
		return s.transition(tx, prev, next, "publish", now)
	})
}

func (s *Store) rollback(tx *sql.Tx, c State, now time.Time) (State, error) {
	if c.KnownGood == "" || c.KnownGood == c.Version || slices.Contains(c.Revoked, c.KnownGood) {
		return c, errors.New("no distinct approved rollback target")
	}
	revoke(&c, c.Version)
	c.Version, c.Rollout, c.Paused = c.KnownGood, 100, false
	fallback, _, err := s.manifest(tx, c, now)
	if err != nil {
		return c, err
	}
	for product := range c.Products {
		if !slices.ContainsFunc(fallback.Assets, func(a updater.ReleaseAsset) bool { return a.Product == product }) {
			return c, errors.New("rollback source is missing a product")
		}
	}
	return c, nil
}

// Change requires the operator to name the revision they inspected. This
// prevents a stale console command from withdrawing a concurrent publication.
func (s *Store) Change(ctx context.Context, channel, action string, expected int64, rollout int) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		prev, err := stateFor(tx, channel)
		if err != nil {
			return err
		}
		if expected != prev.Sequence {
			return errors.New("stale sequence, review status again")
		}
		now := s.now()
		next := prev
		withdrawn := slices.Contains(prev.Revoked, prev.Version)
		if withdrawn && action != "rollback" {
			return errors.New("withdrawn release cannot be resumed")
		}
		switch action {
		case "pause":
			if prev.Paused {
				return errors.New("already paused")
			}
			next.Paused = true
		case "resume":
			if !prev.Paused {
				return errors.New("not paused")
			}
			next.Paused = false
		case "rollout":
			if rollout < 0 || rollout > 100 || rollout == prev.Rollout {
				return errors.New("invalid or unchanged percentage")
			}
			next.Rollout = rollout
		case "mark-good":
			if prev.Paused || prev.Rollout != 100 || prev.KnownGood == prev.Version {
				return errors.New("mark-good requires an active 100% release")
			}
			next.KnownGood = prev.Version
		case "withdraw":
			revoke(&next, next.Version)
			next.Paused, next.Rollout = true, 0
		case "rollback":
			next, err = s.rollback(tx, prev, now)
			if err != nil {
				return err
			}
		default:
			return errors.New("invalid management action")
		}
		return s.transition(tx, prev, next, action, now)
	})
}

// Evaluate both per-product and overall health; never let the larger
// desktop population hide failures (or missing samples) on the CLI.
func (c State) decision(now time.Time) string {
	if c.Paused || slices.Contains(c.Revoked, c.Version) {
		return ""
	}
	p := c.Policy
	promote := p.Step > 0 && c.Rollout > 0 && c.Rollout < 100 && len(c.Products) > 0 &&
		!now.Before(c.Since.Add(time.Duration(p.ObserveMinutes)*time.Minute))
	check := func(m Metrics) bool {
		sampled := m.Reports >= int64(p.MinReports)
		failed := (m.Reports - m.Installed) * 100
		if !sampled || failed >= m.Reports*int64(p.PromoteBelow) {
			promote = false
		}
		return m.Crashed+m.RolledBack >= int64(p.Critical) || sampled && failed >= m.Reports*int64(p.StopAt)
	}
	if check(c.Total) {
		return "stop"
	}
	for _, m := range c.Products {
		if check(*m) {
			return "stop"
		}
	}
	if promote {
		return "promote"
	}
	return ""
}

func (s *Store) evaluate(tx *sql.Tx, c State, now time.Time, recorded bool) error {
	switch c.decision(now) {
	case "stop":
		return s.stop(tx, c, now)
	case "promote":
		next := c
		next.Rollout = min(100, c.Rollout+c.Policy.Step)
		return s.transition(tx, c, next, "auto-promote", now)
	}
	if recorded {
		return save(tx, c)
	}
	return nil
}

// Tick also advances a healthy rollout when its observation period ends
// after its last event, without relying on new HTTP traffic.
func (s *Store) Tick(ctx context.Context) error {
	result := s.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("DELETE FROM used WHERE expires<=?", s.now().Unix())
		return err
	})
	for _, channel := range []string{"stable", "beta", "canary"} {
		err := s.transaction(ctx, func(tx *sql.Tx) error {
			c, err := stateFor(tx, channel)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return s.evaluate(tx, c, s.now(), false)
		})
		result = errors.Join(result, err)
	}
	return result
}

func (s *Store) stop(tx *sql.Tx, c State, now time.Time) error {
	if c.Policy.AutoRollback {
		if target, err := s.rollback(tx, c, now); err == nil {
			return s.transition(tx, c, target, "auto-rollback", now)
		}
	}
	next := c
	revoke(&next, c.Version)
	next.Rollout, next.Paused = 0, true
	return s.transition(tx, c, next, "auto-withdraw", now)
}
