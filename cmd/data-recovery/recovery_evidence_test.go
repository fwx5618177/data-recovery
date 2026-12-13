package appcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/recovery"
)

func TestRecoveryFinalizationIsPartOfTask(t *testing.T) {
	a := &App{engine: recovery.NewEngine()}
	defer a.engine.Shutdown()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, t.TempDir())
	}
	t.Setenv("DATA_RECOVERY_TSA_URL", "")
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "file.txt"), []byte("entry"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.engine.ScanLocalDirectory(t.Context(), source, "local-copy", nil); err != nil {
		t.Fatal(err)
	}
	fileID := a.engine.Results().Files[0].ID
	run := func() *RecoveryTaskStatus {
		t.Helper()
		id, err := a.StartRecoveryTask([]string{fileID}, t.TempDir(), false, false)
		if err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		done := a.recoveryTask.done
		a.mu.Unlock()
		select {
		case <-time.After(5 * time.Second):
			t.Fatal("recovery did not finish")
		case <-done:
		}
		status := a.GetRecoveryTask(id)
		if status == nil || len(status.Records) != 1 || status.Records[0].State != recovery.RecoveryStateSuccess {
			t.Fatalf("missing recovery records: %+v", status)
		}
		return status
	}
	ok := run()
	if ok.State != "completed" || ok.EvidenceDir == "" {
		t.Fatalf("early completion: %+v", ok)
	}
	if _, err := os.Stat(filepath.Join(ok.EvidenceDir, "evidence.zip")); err != nil {
		t.Fatal(err)
	}
	if problems, err := a.VerifyCustody(ok.EvidenceDir); err != nil || len(problems) > 0 {
		t.Fatal(problems, err)
	}
	t.Setenv("DATA_RECOVERY_TSA_URL", "invalid")
	failed := run()
	if failed.State != "failed" || !strings.Contains(failed.Error, "取证附件") {
		t.Fatalf("failed evidence task reported as complete: %+v", failed)
	}
	if content, err := os.ReadFile(failed.Records[0].OutputPath); err != nil || string(content) != "entry" {
		t.Fatal("lost restored file", err)
	}
}

func TestFinalizingTaskCannotBeSuperseded(t *testing.T) {
	a := &App{engine: recovery.NewEngine(), recoveryTask: &recoveryTask{RecoveryTaskStatus: RecoveryTaskStatus{ID: "a", State: "finalizing"}}}
	defer a.engine.Shutdown()
	a.StopRecoveryTask("a")
	if a.GetRecoveryTask("a").State != "finalizing" {
		t.Fatal("late stop cancelled file verification")
	}
	if _, err := a.StartRecoveryTask([]string{"file"}, t.TempDir(), true, false); err == nil {
		t.Fatal("accepted another recovery while exporting evidence")
	}
	if a.canChangeSource() == nil {
		t.Fatal("allowed source change while finalizing")
	}
}
