package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"data-recovery/internal/updater"
)

type policyChange struct {
	action, channel, minimum, bad, target, targetDir string
	expect                                           int64
	rollout                                          int
}

var errPolicy = errors.New("渠道操作与当前清单、预期序号或明确指定的版本不符")

func (p policyChange) run(repo, previous, dest string) error {
	if os.Getenv("UPDATE_CONTROL_URL") != "" || os.Getenv("UPDATE_CONTROL_PUBKEY_B64") != "" {
		return errors.New("此构建使用灰度服务，请在服务端使用 update-control 管理策略")
	}
	if !repositoryPattern.MatchString(repo) || !slices.Contains([]string{"stable", "beta", "canary"}, p.channel) {
		return errPolicy
	}
	key, err := releasePublic(os.Getenv("RELEASE_PUBKEY_B64"))
	if err != nil {
		return err
	}
	priv, err := releasePrivate(os.Getenv("RELEASE_SIGNING_KEY"), key)
	if err != nil {
		return err
	}
	defer clear(priv)
	opt := options{repository: repo, channel: p.channel, key: key}
	current, err := opt.loadSigned(previous)
	if err != nil {
		return err
	}
	var target updater.Manifest
	if p.action == "rollback" {
		if p.targetDir == "" || p.target == "" {
			return errPolicy
		}
		target, err = opt.loadSigned(p.targetDir)
		if err != nil {
			return err
		}
	}
	next, err := p.change(current, target, time.Now().UTC().Truncate(time.Second))
	if err != nil {
		return err
	}
	body, err := json.Marshal(next)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(priv, body)
	if !ed25519.Verify(key, body, sig) {
		return errKey
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	leaf := "update-" + p.channel + ".json"
	if err = writeNew(root, leaf, body); err != nil {
		return err
	}
	if err = writeNew(root, leaf+".sig", sig); err != nil {
		return err
	}
	fmt.Printf("channel=%s version=%s sequence=%d rollout=%d paused=%t minimum=%s revoked=%v\n", next.Channel, next.Version, next.Sequence, next.Rollout, next.Paused, next.MinimumVersion, next.Revoked)
	return nil
}

func (p policyChange) change(m, target updater.Manifest, now time.Time) (updater.Manifest, error) {
	if p.expect <= 0 || m.Sequence != p.expect || m.Channel != p.channel || updater.ValidateManifest(m, now) != nil ||
		p.action != "rollback" && (p.target != "" || p.targetDir != "") ||
		p.action != "withdraw" && p.action != "rollback" && p.bad != "" ||
		p.action != "rollout" && p.rollout != -1 ||
		p.action != "rollback" && slices.Contains(m.Revoked, m.Version) {
		return updater.Manifest{}, errPolicy
	}
	switch p.action {
	case "rollout":
		if p.rollout < 0 || p.rollout > 100 {
			return updater.Manifest{}, errPolicy
		}
		m.Rollout = p.rollout
	case "pause":
		m.Paused = true
	case "resume":
		m.Paused = false
	case "withdraw", "rollback":
		if p.bad == "" || p.bad != m.Version {
			return updater.Manifest{}, errPolicy
		}
		m.Revoked = slices.Clone(m.Revoked)
		if !slices.Contains(m.Revoked, m.Version) {
			m.Revoked = append(m.Revoked, m.Version)
		}
		m.Paused = true
		if p.action == "rollback" {
			cmp, err := updater.CompareRelease(p.target, m.Version)
			if err != nil || cmp >= 0 || p.target != target.Version || target.Channel != m.Channel || target.Sequence >= m.Sequence ||
				!safeDeltaBase(target) || slices.Contains(m.Revoked, p.target) || updater.ValidateManifest(target, now) != nil {
				return updater.Manifest{}, errPolicy
			}
			for _, v := range target.Revoked {
				if !slices.Contains(m.Revoked, v) {
					m.Revoked = append(m.Revoked, v)
				}
			}
			// Use the signed complete target. A revoked installation can
			// never be the source of a patch for the replacement.
			m.Assets = slices.Clone(target.Assets)
			for i := range m.Assets {
				m.Assets[i].Delta = nil
			}
			m.Version, m.Notes, m.Paused = p.target, target.Notes, false
		}
	default:
		return updater.Manifest{}, errPolicy
	}
	switch p.minimum {
	case "":
	case "none":
		m.MinimumVersion = ""
	default:
		m.MinimumVersion = p.minimum
	}
	m.PublishedAt = now
	m.ExpiresAt = now.Add(365 * 24 * time.Hour)
	m.Sequence = max(now.Unix(), m.Sequence+1)
	if err := updater.ValidateManifest(m, now); err != nil {
		return updater.Manifest{}, err
	}
	return m, nil
}
