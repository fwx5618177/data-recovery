package updater

import (
	"testing"
	"time"
)

func TestInterruptedInstallRetriesWithoutDiscardingStagedPackage(t *testing.T) {
	l := newClientLab(t, false)
	p := l.stage()
	if err := SetSettings("cli", Preferences{Mode: "silent", Channel: "stable", IntervalMinutes: 15}); err != nil {
		t.Fatal(err)
	}
	var state installation
	if err := state.record(*p, "installing"); err != nil {
		t.Fatal(err)
	}
	r, err := l.client.AutomaticCheck(t.Context())
	if err != nil || r.HasUpdate || r.Reason != "retry_wait" {
		t.Fatal("expected backoff", r, err)
	}
	if cleared, err := l.client.DiscardStale(r); err != nil || cleared {
		t.Fatal("lost staged package while waiting", cleared, err)
	}
	state.Last.Time = time.Now().Add(-6 * time.Minute).UTC().Format(time.RFC3339Nano)
	if err := writeRecord("cli", stateName, state); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockUpdate("cli", "install.lock")
	if err != nil {
		t.Fatal(err)
	}
	active, err := LastInstall("cli")
	allowed := AutomaticAllowed("cli", p.Version, true)
	unlock()
	if err != nil || active == nil || active.Status != "installing" || allowed {
		t.Fatal("raced active helper", active, err)
	}
	last, err := LastInstall("cli")
	if err != nil || last == nil || last.Status != "failed" {
		t.Fatal("orphan still marked installing", last, err)
	}
	if _, err := l.client.StageAutomatic(t.Context(), p.Version, nil); err != nil || l.downloads != 1 {
		t.Fatal("staged package not reused", err, l.downloads)
	}
}

func TestFailedInstallRetryLimitSurvivesRestart(t *testing.T) {
	l := newClientLab(t, false)
	p := l.stage()
	for attempt := 1; attempt <= 3; attempt++ {
		state, err := getInstallation("cli")
		if err != nil {
			t.Fatal(err)
		}
		if err := state.record(*p, "installing"); err != nil {
			t.Fatal(err)
		}
		if err := state.record(*p, "failed"); err != nil {
			t.Fatal(err)
		}
		for _, minutes := range []int{1, 6, 31} {
			state.Last.Time = time.Now().Add(-time.Duration(minutes) * time.Minute).UTC().Format(time.RFC3339Nano)
			if err := writeRecord("cli", stateName, state); err != nil {
				t.Fatal(err)
			}
			want := attempt == 1 && minutes >= 5 || attempt == 2 && minutes >= 30
			if AutomaticAllowed("cli", p.Version, true) != want {
				t.Fatalf("attempt %d after %d minutes: expected retry=%t", attempt, minutes, want)
			}
		}
	}
	if !AutomaticAllowed("cli", "v2.0.1", false) {
		t.Fatal("next release blocked")
	}
	if r, err := l.client.Check(t.Context()); err != nil || !r.HasUpdate {
		t.Fatal("manual retry blocked", r, err)
	}
}

func TestAutomaticRetryNeverReplaysUnsafeInstall(t *testing.T) {
	l := newClientLab(t, false)
	for _, status := range []string{"rolled-back", "rollback-failed", "unexpected"} {
		s := installation{Last: InstallStatus{Product: "cli", Version: l.source.Version, PreviousVersion: Version, Status: status, Time: l.now.Add(-24 * time.Hour).Format(time.RFC3339Nano)}}
		if err := writeRecord("cli", stateName, s); err != nil {
			t.Fatal(err)
		}
		if AutomaticAllowed("cli", l.source.Version, true) {
			t.Fatal(status)
		}
	}
}
