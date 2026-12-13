package appcore

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/recovery"
)

func TestWishDesktopReviewAndCancellation(t *testing.T) {
	a := &App{ctx: t.Context(), engine: recovery.NewEngine()}
	dir := t.TempDir()
	name := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(name, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().AddDate(-1, 0, 0)
	if err := os.Chtimes(name, past, past); err != nil {
		t.Fatal(err)
	}
	plan, err := a.PlanWish("检查存储空间", "")
	if err != nil {
		t.Fatal(err)
	}
	view, err := a.InspectWish(plan.Digest, []string{dir}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if view.Inventory.Cold != nil || view.Inventory.ColdFiles != 1 || view.Approval != "" {
		t.Fatalf("Unexpected summary %+v", view)
	}
	digest := view.Inventory.Digest
	files, err := a.WishFiles(digest, 0)
	if err != nil || len(files) != 1 || files[0].Path != "old.txt" {
		t.Fatal(files, err)
	}
	files[0].Path = "changed"
	again, err := a.WishFiles(digest, 0)
	if err != nil || again[0].Path != "old.txt" {
		t.Fatal(again, err)
	}
	next, err := a.PlanWish("归档冷数据", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.WishFiles(digest, 0); err == nil {
		t.Fatal("old inventory was still usable")
	}
	if _, err = a.InspectWish(plan.Digest, []string{dir}, nil, ""); err == nil {
		t.Fatal("expired plan accepted")
	}
	if _, err = a.ArchiveWish(next.Digest, digest, ""); err == nil {
		t.Fatal("analysis approved an archive")
	}
	ctx, _, done, err := a.beginWish(next.Digest, "archive")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.PlanWish("检查存储空间", ""); err == nil {
		t.Error("an active job was replaced")
	}
	if _, _, _, err = a.beginWish(next.Digest, "archive"); err == nil {
		t.Error("overlapping jobs accepted")
	}
	a.StopWish()
	if ctx.Err() == nil {
		t.Error("task not cancelled")
	}
	done()
	if _, err = a.PlanWish("检查存储空间", ""); err != nil {
		t.Fatal(err)
	}
}
