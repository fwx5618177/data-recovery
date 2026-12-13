package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

func pipeJob(t *testing.T, job backgroundJob) backgroundJob {
	t.Helper()
	if _, err := job.parse(false); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(job)
	if err != nil {
		t.Fatal(err)
	}
	var child backgroundJob
	if err = json.NewDecoder(bytes.NewReader(data)).Decode(&child); err != nil {
		t.Fatal(err)
	}
	return child
}

func replaceMCPImage(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		return err
	}
	// Identical length, contents, and mtime, but a different file.
	if err := os.WriteFile(path, make([]byte, info.Size()), 0600); err != nil {
		return err
	}
	return os.Chtimes(path, info.ModTime(), info.ModTime())
}

func TestMCPChildAuthorization(t *testing.T) {
	for _, mode := range []string{"pass", "replace", "redirect", "root", "reopen"} {
		t.Run(mode, func(t *testing.T) {
			fixture := mcpTestSession(t)
			src := fixture.sources[1]
			s := &mcpSession{}
			if err := s.configure([]string{"--root", fixture.root, "--source", fixture.sources[0], "--source", src}); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(s.root, "out")
			job := pipeJob(t, s.job([]string{"--output", out, "--passes", "2", src}, []int{2}))
			if job.Authorization == nil || len(job.Authorization.Sources) != 1 || job.Authorization.Sources[0].Path != src {
				t.Fatal("missing or excessive grants")
			}
			switch mode {
			case "pass":
				b, err := job.run(t.Context(), false)
				if err != nil || b.Status != "complete" || b.Items[0].Pass != 2 {
					t.Fatal(b, err)
				}
				return
			case "replace":
				if err := replaceMCPImage(src); err != nil {
					t.Fatal(err)
				}
			case "redirect":
				if err := os.Remove(src); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(s.sources[0], src); err != nil {
					t.Skip(err)
				}
			case "root":
				if err := os.Rename(s.root, s.root+".saved"); err != nil {
					t.Fatal(err)
				}
				defer os.RemoveAll(s.root + ".saved")
				if err := os.Mkdir(s.root, 0700); err != nil {
					t.Fatal(err)
				}
			case "reopen":
				if runtime.GOOS == "windows" {
					t.Skip("Windows may prevent replacement while a reader holds the file open")
				}
				p, err := job.parse(false)
				if err != nil {
					t.Fatal(err)
				}
				swapped := false
				p.Progress = func(_ int, r *surface.Result) error {
					if !swapped && r.Status == "running" {
						swapped = true
						return replaceMCPImage(src)
					}
					return nil
				}
				b, err := surfacebatch.Run(t.Context(), *p)
				if !swapped || err == nil || b.Status != "failed" || !strings.Contains(b.Items[0].Error, "授权镜像") {
					t.Fatalf("replacement during fingerprint re-open: %+v %v", b, err)
				}
				return
			}
			if _, err := job.run(t.Context(), false); err == nil {
				t.Fatal("accepted changed authorization")
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatalf("created output on mismatch: %v", err)
			}
		})
	}
}

func TestMCPChildOfflineSource(t *testing.T) {
	fixture := mcpTestSession(t)
	first, second := fixture.sources[0], fixture.sources[1]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := filepath.Join(fixture.root, "old")
	_, err := surfacebatch.Run(ctx, surfacebatch.Request{Prefix: "HDD", Root: old, Paths: fixture.sources,
		Jobs: 1, Opt: diagnosticOptions(), Progress: func(i int, r *surface.Result) error {
			if i == 1 && r.Status == "running" {
				cancel()
			}
			return nil
		}})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	args := []string{"--root", fixture.root, "--offline-source", first, "--source", second}
	if err := (&mcpSession{}).configure(args); err == nil {
		t.Fatal("present file accepted as offline")
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	s := &mcpSession{}
	if err := s.configure(args); err != nil {
		t.Fatal(err)
	}
	value, err := s.call("sources", nil)
	if err != nil || value.([]object)[0]["offline"] != true {
		t.Fatal(value, err)
	}
	if _, err = s.call("surface_start", json.RawMessage(`{"batch":"new","sources":[1]}`)); err == nil {
		t.Fatal("new scan accepted an offline source")
	}
	s.startTask = func(args []string) (any, error) {
		return pipeJob(t, s.job(args, []int{1, 2})).run(t.Context(), false)
	}
	value, err = s.call("surface_start", json.RawMessage(`{"batch":"new","sources":[1,2],"resumeBatch":"old"}`))
	if err != nil {
		t.Fatal(err)
	}
	b := value.(*surfacebatch.Batch)
	if b.Status != "complete" || b.Items[0].Disposition != "reused" || b.Items[1].Disposition != "resumed" {
		t.Fatal(b)
	}
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	args[4] = "--offline-source"
	s = &mcpSession{}
	if err := s.configure(args); err != nil {
		t.Fatal(err)
	}
	job := s.job([]string{"--output", filepath.Join(s.root, "refuse"), "--resume-batch", old, first, second}, []int{1, 2})
	if _, err := job.run(t.Context(), false); err == nil || !strings.Contains(err.Error(), "离线来源") {
		t.Fatal("resuming unfinished offline source", err)
	}
}
