package surfacebatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/surface"
)

func TestControlDeviceGrantOnlyUsesTaskMetadata(t *testing.T) {
	// Fake device labels are only compared as strings. No device or SMART call.
	const device = `\\.\PhysicalDrive99999999`
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(base, "synthetic")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	root, err := GrantFile(base, info)
	if err != nil {
		t.Fatal(err)
	}
	auth := Authorization{Root: root, Sources: []Grant{{Path: device}}}
	lock, err := surface.ClaimDirectory(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	plan := batchPlan{
		Schema: planSchema, Prefix: "HDD", Images: []imageStamp{{}}, Paths: []string{device}, Jobs: 1,
		Opt: surface.Options{Serial: "TEST-SERIAL", RequireSmart: true, BlockBytes: 4096, Timeout: time.Second, MaxErrors: 1},
	}
	set := func() {
		t.Helper()
		digest, _, e := planDigest(&plan)
		if e != nil {
			t.Fatal(e)
		}
		task := TaskInfo{Schema: taskSchema, ID: "synthetic", Status: "running", PlanSHA256: digest, Requested: 1, Output: dir, Updated: time.Now()}
		if e = surface.SaveJSON(filepath.Join(dir, "plan.json"), plan); e != nil {
			t.Fatal(e)
		}
		if e = surface.SaveJSON(filepath.Join(dir, "task.json"), task); e != nil {
			t.Fatal(e)
		}
	}
	set()
	if _, err = auth.Control("task-pause", dir); err != nil {
		t.Fatal(err)
	}
	plan.Opt.Serial = ""
	plan.Serials = []string{"TEST-SERIAL"}
	set()
	if _, err = auth.Control("task-resume", dir); err != nil {
		t.Fatal(err)
	}
	plan.Opt.RequireSmart = false
	set()
	if _, err = auth.Control("task-resume", dir); err == nil {
		t.Fatal("accepted a device task without SMART")
	}
	plan.Opt.RequireSmart = true
	plan.Paths[0] = device + "0"
	set()
	if _, err = auth.Control("task-cancel", dir); err == nil {
		t.Fatal("accepted an unauthorized device")
	}
	plan.Paths[0] = device
	if err = surface.SaveJSON(filepath.Join(dir, "plan.json"), plan); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Control("task-cancel", dir); err == nil {
		t.Fatal("accepted plan not matching task digest")
	}
	set()
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = auth.Control("task-cancel", dir); err == nil {
		t.Fatal("accepted fresh heartbeat without a live lock")
	}
}
