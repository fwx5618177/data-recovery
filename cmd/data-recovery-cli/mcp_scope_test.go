package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/types"
)

func scopedMCP(t *testing.T, root string, args ...string) *mcpSession {
	t.Helper()
	s := &mcpSession{}
	if err := s.configure(append([]string{"--root", root}, args...)); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMCPCatalogHashBindsContent(t *testing.T) {
	fixture := mcpTestSession(t)
	p := filepath.Join(fixture.root, "catalog.json")
	r := targetrecovery.Report{
		ScanResult: &types.ScanResult{Files: []*types.RecoveredFile{{
			ID: "file-1", FileName: "经营年报.csv", IsDeleted: true, Source: "fat", Extension: "csv", Size: 512,
		}}},
		DrivePath: fixture.sources[0], SourceFingerprint: strings.Repeat("a", 64), Mode: "full", Completed: true,
	}
	if err := targetrecovery.WriteReport(p, r); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"request":"找回误删的年报"}`)
	if _, err := scopedMCP(t, fixture.root).call("wish_candidates", args); err == nil {
		t.Fatal("missing grant accepted")
	}
	s := scopedMCP(t, fixture.root, "--catalog", "catalog.json")
	v, err := s.call("wish_candidates", args)
	if err != nil || v.(*targetrecovery.Review).MatchCount != 1 {
		t.Fatal(v, err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	modified := s.catalog.info.ModTime()
	b = bytes.Replace(b, []byte("经营年报"), []byte("公司年报"), 1)
	if err = os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chtimes(p, modified, modified); err != nil {
		t.Fatal(err)
	}
	if !s.catalog.current() {
		t.Fatal("test did not preserve identity, size and mtime")
	}
	if v, err = s.call("wish_candidates", args); err == nil || v != nil {
		t.Fatal("returned data from changed catalog", v, err)
	}
}

func TestMCPGrantBoundBeforeFirstRequest(t *testing.T) {
	for _, name := range []string{"inventory", "reports"} {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			rep, inv := filepath.Join(base, "reports"), filepath.Join(base, "inventory")
			for _, p := range []string{rep, inv} {
				if err := os.Mkdir(p, 0700); err != nil {
					t.Fatal(err)
				}
			}
			s := scopedMCP(t, rep, "--inventory", inv)
			p := filepath.Join(base, name)
			if err := os.Rename(p, p+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := s.call("storage_summary", json.RawMessage(`{"directories":[1]}`)); err == nil {
				t.Fatal("accepted a different directory at the authorized name")
			}
		})
	}
}

// Windows refuses reads of a locked byte range even on an empty file. Copy
// each empty lock as an ordinary file, without transferring the live lock.
type taskSnapshotFS struct{ fs.FS }

func (s taskSnapshotFS) Open(name string) (fs.File, error) {
	if filepath.Base(name) == ".surface.lock" {
		info, err := fs.Stat(s.FS, name)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() || info.Size() != 0 {
			return nil, fs.ErrInvalid
		}
		return fstest.MapFS{name: {Mode: info.Mode()}}.Open(name)
	}
	return s.FS.Open(name)
}

func TestMCPControlsRequireAllActiveSources(t *testing.T) {
	f := mcpTestSession(t)
	dir := filepath.Join(f.root, "running")
	ready, done := make(chan struct{}), make(chan struct{})
	gate := sync.OnceFunc(func() { close(ready) })
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		defer close(done)
		_, _ = surfacebatch.Run(ctx, surfacebatch.Request{
			Root: dir, Prefix: "HDD", Paths: f.sources, Jobs: 1, Opt: diagnosticOptions(),
			Progress: func(_ int, r *surface.Result) error {
				if r.Status == "running" {
					gate()
					<-ctx.Done()
				}
				return ctx.Err()
			},
		})
	}()
	defer func() { stop(); <-done }()
	select {
	case <-ready:
	case <-done:
		t.Fatal("synthetic scan ended before the first progress callback")
	case <-time.After(5 * time.Second):
		t.Fatal("synthetic scan did not start")
	}
	args := json.RawMessage(`{"batch":"running"}`)
	for _, s := range []*mcpSession{scopedMCP(t, f.root), scopedMCP(t, f.root, "--source", f.sources[0])} {
		if _, err := s.call("task_status", args); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"task_pause", "task_resume", "task_cancel"} {
			if _, err := s.call(action, args); err == nil {
				t.Fatal(action, "accepted incomplete grants")
			}
		}
	}
	// A newly connected client with the complete grants may control it.
	s := scopedMCP(t, f.root, "--source", f.sources[1], "--source", f.sources[0])
	if _, err := s.call("task_pause", args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".pause")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("task_resume", args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".pause")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	// A copied directory and an alias must not stand in for the live task.
	if err := os.CopyFS(filepath.Join(f.root, "copy"), taskSnapshotFS{os.DirFS(dir)}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("task_pause", json.RawMessage(`{"batch":"copy"}`)); err == nil {
		t.Fatal("accepted copied batch")
	}
	if err := os.Symlink(dir, filepath.Join(f.root, "alias")); err == nil {
		if _, err := s.call("task_pause", json.RawMessage(`{"batch":"alias"}`)); err == nil {
			t.Fatal("accepted linked batch")
		}
	}
	if _, err := s.call("task_cancel", args); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".cancel")); err != nil {
		t.Fatal(err)
	}
}
