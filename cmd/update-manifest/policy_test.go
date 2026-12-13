package main

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"data-recovery/internal/updater"
)

func TestReleaseManualPolicy(t *testing.T) {
	key, priv, pin, pem := signingKeys(t)
	t.Setenv("RELEASE_PUBKEY_B64", pin)
	t.Setenv("RELEASE_SIGNING_KEY", pem)
	t.Setenv("UPDATE_CONTROL_URL", "")
	t.Setenv("UPDATE_CONTROL_PUBKEY_B64", "")
	first := prepareAssets(t, key, "v3.0.0", 1)
	if err := first.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	second := prepareAssets(t, key, "v3.0.1", 2)
	second.previous = first.dir
	old, err := second.verifyPrevious()
	if err != nil {
		t.Fatal(err)
	}
	percent := 1
	second.initialRollout = &percent
	second.old = old
	if err = second.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	current, err := second.loadSigned(second.dir)
	if err != nil || current.Rollout != 1 {
		t.Fatal(err, current.Rollout)
	}
	dir := second.dir
	do := func(p policyChange) updater.Manifest {
		t.Helper()
		next := t.TempDir()
		p.expect = current.Sequence
		p.channel = current.Channel
		if err := p.run(testRepo, dir, next); err != nil {
			t.Fatal(p.action, err)
		}
		body, sig := releaseRead(t, next, "update-stable.json"), releaseRead(t, next, "update-stable.json.sig")
		m, e := second.loadSigned(next)
		if e != nil || m.Sequence <= p.expect || !ed25519.Verify(key, body, sig) {
			t.Fatal("invalid signed sequence", e)
		}
		if err := p.run(testRepo, next, t.TempDir()); err == nil {
			t.Fatal("replayed stale sequence", p.action)
		}
		dir, current = next, m
		return m
	}
	if m := do(policyChange{action: "rollout", rollout: 17, minimum: "v3.0.0"}); m.Rollout != 17 || m.MinimumVersion != "v3.0.0" {
		t.Fatal("rollout")
	}
	if m := do(policyChange{action: "pause", rollout: -1}); !m.Paused {
		t.Fatal("not paused")
	}
	if m := do(policyChange{action: "resume", rollout: -1, minimum: "none"}); m.Paused || m.MinimumVersion != "" {
		t.Fatal("resume")
	}
	if m := do(policyChange{action: "withdraw", rollout: -1, bad: second.version}); !m.Paused || !slices.Contains(m.Revoked, second.version) {
		t.Fatal("withdraw")
	}
	now := time.Now().UTC()
	for _, p := range []policyChange{{action: "resume", rollout: -1}, {action: "rollout", rollout: 100}, {action: "rollback", rollout: -1, bad: first.version, target: first.version}} {
		p.expect, p.channel = current.Sequence, current.Channel
		if _, e := p.change(current, old, now); e == nil {
			t.Fatal("reactivated withdrawn version", p.action)
		}
	}
	// An explicit new signed release can succeed without the withdrawn
	// package bytes being present. Never make it a delta source.
	next := prepareAssets(t, key, "v3.0.2", 3)
	next.previous = dir
	next.old, err = next.verifyPrevious()
	if err != nil {
		t.Fatal(err)
	}
	next.deltas = true
	if err = next.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	nextSigned, e := next.loadSigned(next.dir)
	if e != nil || nextSigned.Paused || !slices.Contains(nextSigned.Revoked, second.version) {
		t.Fatal("lost revocations", e)
	}
	for _, a := range nextSigned.Assets {
		if a.Delta != nil {
			t.Fatal("generated patch against withdrawn version")
		}
	}
	rolled := do(policyChange{action: "rollback", rollout: -1, bad: second.version, target: first.version, targetDir: first.dir})
	if rolled.Paused || rolled.Version != first.version || !slices.Contains(rolled.Revoked, second.version) {
		t.Fatal("rollback failure")
	}
	second.previous = dir
	if _, err = second.verifyPrevious(); err == nil {
		t.Fatal("allowed republishing withdrawn tag")
	}
	p := policyChange{action: "rollback", rollout: -1, bad: first.version, target: second.version, targetDir: second.dir, channel: "stable", expect: rolled.Sequence}
	if err = p.run(testRepo, dir, t.TempDir()); err == nil {
		t.Fatal("allowed rollback to revoked version")
	}
	if err = os.WriteFile(filepath.Join(first.dir, "update-stable.json.sig"), make([]byte, 64), 0600); err != nil {
		t.Fatal(err)
	}
	p = policyChange{action: "rollback", rollout: -1, bad: second.version, target: first.version, targetDir: first.dir, channel: "stable", expect: second.old.Sequence + 1}
	if err = p.run(testRepo, second.dir, t.TempDir()); err == nil {
		t.Fatal("accepted unverified target")
	}
	t.Setenv("UPDATE_CONTROL_URL", "https://policy.example")
	p = policyChange{action: "pause", rollout: -1, channel: "stable", expect: rolled.Sequence}
	if err = p.run(testRepo, dir, t.TempDir()); err == nil {
		t.Fatal("overrode service-managed channel")
	}
}

func TestReleasePolicyRefusesInconsistentActions(t *testing.T) {
	now := time.Now().UTC()
	m := updater.Manifest{Schema: 1, Channel: "stable", Version: "v3.0.0", Sequence: 99, PublishedAt: now, ExpiresAt: now.Add(time.Hour), Assets: assetMatrix(testRepo, "v3.0.0")}
	for i := range m.Assets {
		m.Assets[i].SizeBytes = 42
		m.Assets[i].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	}
	for _, p := range []policyChange{
		{action: "rollout", rollout: -1}, {action: "rollout", rollout: 101}, {action: "pause", rollout: 2},
		{action: "resume", rollout: -1, minimum: "v3.1.0"}, {action: "withdraw", rollout: -1},
		{action: "withdraw", rollout: -1, bad: "v2.1.0"}, {action: "rollback", rollout: -1, bad: "v3.0.0", target: "v2.0.0"},
		{action: "pause", rollout: -1, target: "v2.0.0"}, {action: "unknown", rollout: -1},
	} {
		p.expect, p.channel = m.Sequence, m.Channel
		if _, err := p.change(m, m, now); err == nil {
			t.Fatal("accepted invalid instruction", p)
		}
	}
}
