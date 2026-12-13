package appcore

import (
	"data-recovery/internal/recovery"
	"testing"
	"time"
)

func TestRecoveryTaskTargetsOnlyCurrentID(t *testing.T) {
	a := &App{engine: recovery.NewEngine(), recoveryTask: &recoveryTask{RecoveryTaskStatus: RecoveryTaskStatus{ID: "current", State: "running"}}}
	defer a.engine.Shutdown()
	a.StopRecoveryTask("old")
	a.StopRecoveryTask("")
	if a.GetRecoveryTask("old") != nil || a.GetRecoveryTask("current").State != "running" {
		t.Fatal("stale task request")
	}
	snapshot := a.GetRecoveryTask("current")
	a.StopRecoveryTask("current")
	a.StopRecoveryTask("current")
	s := a.GetRecoveryTask("current")
	if snapshot.State != "running" || s.State != "stopping" || s.Sequence != 1 {
		t.Fatal(s)
	}
	if _, err := a.StartRecoveryTask([]string{"file"}, t.TempDir(), true, false); err == nil {
		t.Fatal("overlapping recovery")
	}
}

func TestRecoveryTaskFailureDoesNotReuseRecords(t *testing.T) {
	a := &App{engine: recovery.NewEngine()}
	defer a.engine.Shutdown()
	a.engine.SetLocalSource(t.TempDir())
	id, err := a.StartRecoveryTask([]string{"missing"}, t.TempDir(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s := a.GetRecoveryTask(id); s != nil && s.State == "failed" {
			if s.Sequence == 0 || len(s.Records) != 0 || s.Error == "" {
				t.Fatal(s)
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(a.GetRecoveryTask(id))
}
