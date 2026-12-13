package updater

import (
	"runtime"
	"strings"
	"testing"
)

// The signed metadata, not filename substrings, determines compatibility.
func TestAssetMatching_Rules(t *testing.T) {
	m := Manifest{Assets: []ReleaseAsset{
		{Product: "cli", OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "desktop-universal.zip"},
		{Product: "desktop", OS: runtime.GOOS, Arch: "wrong", Name: "desktop-" + runtime.GOOS + "-" + runtime.GOARCH + ".zip"},
		{Product: "desktop", OS: "other", Arch: runtime.GOARCH, Name: "desktop-" + runtime.GOOS + ".zip"},
	}}
	if _, err := releaseTarget(m, "desktop"); err == nil {
		t.Fatal("fallback crossed a platform or product boundary")
	}
	m.Assets = append(m.Assets, ReleaseAsset{Product: "desktop", OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "package.zip"})
	got, err := releaseTarget(m, "desktop")
	if err != nil || got.Name != "package.zip" {
		t.Fatal(got, err)
	}
}

func TestCohortThresholdAndOverrides(t *testing.T) {
	id := strings.Repeat("a", 64)
	for channel, bucket := range map[string]int{"stable": 62, "beta": 84, "canary": 44} {
		if got := cohort(id, channel); got != bucket {
			t.Fatalf("changed cohort %s %d", channel, got)
		}
		m := Manifest{Channel: channel, Version: "v2.0.0"}
		for m.Rollout = 0; m.Rollout <= 100; m.Rollout++ {
			got, required, rollback, _ := decision(m, "v1.0.0", id)
			if got != (m.Rollout > bucket) || required || rollback {
				t.Fatalf("%s rollout %d", channel, m.Rollout)
			}
		}
	}
	m := Manifest{Channel: "stable", Version: "v2.0.0", Allow: []string{id}}
	expect := func(current, reason string, required, rollback bool) {
		t.Helper()
		yes, force, back, why := decision(m, current, id)
		if yes != (reason == "available") || force != required || back != rollback || why != reason {
			t.Fatalf("unexpected decision %v %v %v %s", yes, force, back, why)
		}
	}
	expect("v1.0.0", "available", false, false)
	m.MinimumVersion = "v1.9.0"
	m.Allow = nil
	expect("v1.0.0", "available", true, false)
	m.Deny = []string{id}
	expect("v1.0.0", "denied", false, false)
	m.Deny = nil
	expect("v3.0.0", "older", false, false)
	m.Revoked = []string{"v3.0.0"}
	expect("v3.0.0", "available", true, true)
	m.Paused = true
	expect("v3.0.0", "paused", false, false)
	m.Paused = false
	m.Revoked = append(m.Revoked, m.Version)
	expect("v3.0.0", "revoked", false, false)
}
