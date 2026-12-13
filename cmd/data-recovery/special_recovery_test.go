package appcore

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSpecialFailedBatchDoesNotReportSuccess(t *testing.T) {
	app := appWithStore(t, t.TempDir())
	dir := t.TempDir()
	file := filepath.Join(dir, "missing.txt")
	checkSession(t, os.WriteFile(file, []byte("original"), 0600))
	checkSession(t, app.engine.ScanLocalDirectory(t.Context(), dir, "local-copy", nil))
	id := app.engine.Results().Files[0].ID
	checkSession(t, os.Rename(file, file+".old"))
	got, err := app.StartRecoveryTask([]string{id}, t.TempDir(), false, false)
	checkSession(t, err)
	<-app.recoveryTask.done
	status := app.GetRecoveryTask(got)
	if status.State != "failed" || status.Error == "" || len(status.Records) != 1 || status.Records[0].OutputPath != "" {
		t.Fatalf("all failed batch reported success: %+v", status)
	}
}

// Simulate the directory layout left by idevicebackup2. Do not run it.
func TestSpecialIOSBackupUsesSelectedDeviceSubdirectory(t *testing.T) {
	app := appWithStore(t, t.TempDir())
	dest := t.TempDir()
	const udid = "1111111111111111111111111111111111111111"
	root := filepath.Join(dest, udid)
	checkSession(t, os.MkdirAll(filepath.Join(root, "ab"), 0700))
	checkSession(t, os.WriteFile(filepath.Join(root, "Manifest.plist"), []byte("<plist><dict><key>IsEncrypted</key><false/></dict></plist>"), 0600))
	payload := filepath.Join(root, "ab", "ab01")
	checkSession(t, os.WriteFile(payload, []byte("proof"), 0600))
	db, err := sql.Open("sqlite", filepath.Join(root, "Manifest.db"))
	checkSession(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	checkSession(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), "CREATE TABLE Files (fileID TEXT, domain TEXT, relativePath TEXT, flags INTEGER, file BLOB)")
	checkSession(t, err)
	_, err = tx.ExecContext(t.Context(), "INSERT INTO Files VALUES ('ab01','HomeDomain','proof.txt',1,NULL)")
	checkSession(t, err)
	checkSession(t, tx.Commit())
	checkSession(t, db.Close())
	if app.scanTriggeredIOSBackup(dest, "other", "") == nil {
		t.Fatal("used unrelated backup")
	}
	checkSession(t, app.scanTriggeredIOSBackup(dest, udid, ""))
	waitScan(t, app)
	files := app.engine.Results().Files
	if len(files) != 1 || files[0].Size != 5 {
		t.Fatalf("unreadable backup %+v", files)
	}
	id := files[0].ID
	b, err := app.engine.ReadFilePreview(id, 5)
	checkSession(t, err)
	if string(b) != "proof" {
		t.Fatalf("got %q", b)
	}
	task, err := app.StartRecoveryTask([]string{id}, t.TempDir(), false, false)
	checkSession(t, err)
	<-app.recoveryTask.done
	status := app.GetRecoveryTask(task)
	if status.State != "completed" || len(status.Records) != 1 {
		t.Fatalf("recovery %+v", status)
	}
	b, err = os.ReadFile(status.Records[0].OutputPath)
	checkSession(t, err)
	if string(b) != "proof" {
		t.Fatalf("got %q", b)
	}
	checkSession(t, os.Rename(payload, payload+".old"))
	checkSession(t, os.WriteFile(payload, []byte("wrong"), 0600))
	if _, err = app.engine.ReadFilePreview(id, 5); err == nil {
		t.Fatal("stale iOS source accepted")
	}
}
