package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/surface"
	"data-recovery/internal/surfacebatch"
)

func TestMCPStdio(t *testing.T) {
	root := t.TempDir()
	image := filepath.Join(root, "disk.img")
	if err := os.WriteFile(image, []byte("test image"), 0600); err != nil {
		t.Fatal(err)
	}
	requests := []string{
		"broken", "[]", `{"jsonrpc":"2.0","id":null,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":{"id":1},"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping","Method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":"hello","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"sources","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"sources","arguments":{"sources":[1]}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"sources","arguments":{"batch":"x","batch":"y"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"task_list","bogus":true}}`,
	}
	var out bytes.Buffer
	if err := serveMCP([]string{"--root", root, "--source", image}, strings.NewReader(strings.Join(requests, "\n")), &out); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(out.Bytes()), []byte{'\n'})
	if len(lines) != len(requests)-1 {
		t.Fatalf("unexpected notifications or logging: %s", out.String())
	}
	for i, line := range lines {
		var r struct {
			ID    any `json:"id"`
			Error struct {
				Code int `json:"code"`
			} `json:"error"`
			Result struct {
				Version string   `json:"protocolVersion"`
				Tools   []object `json:"tools"`
				Data    object   `json:"structuredContent"`
				IsError bool     `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		expected := []int{-32700, -32600, -32600, -32600, -32600, -32002, -32602, 0, 0, 0, 0, -32600, -32602}
		if r.Error.Code != expected[i] {
			t.Fatalf("response %d: %s", i, line)
		}
		switch i {
		case 7:
			if r.ID != "hello" || r.Result.Version != "2025-06-18" {
				t.Fatal(string(line))
			}
		case 8:
			if len(r.Result.Tools) != len(mcpTools()) {
				t.Fatal(string(line))
			}
		case 9:
			if r.Result.IsError || len(r.Result.Data["data"].([]any)) != 1 {
				t.Fatal(string(line))
			}
		case 10:
			if !r.Result.IsError || r.Result.Data["error"] == nil {
				t.Fatal(string(line))
			}
		}
	}
}

func mcpTestSession(t *testing.T) *mcpSession {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	s := &mcpSession{root: root, rootInfo: rootInfo, imageInfo: map[string]os.FileInfo{}}
	s.startTask = func(args []string) (any, error) { t.Fatalf("unexpected launch: %v", args); return nil, nil }
	for _, file := range []string{"a.img", "b.img"} {
		path := filepath.Join(root, file)
		if err := os.WriteFile(path, make([]byte, 1<<16), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		s.sources = append(s.sources, path)
		s.imageInfo[path] = info
	}
	return s
}

func TestMCPAllowlistAndSchema(t *testing.T) {
	s := mcpTestSession(t)
	for _, args := range []string{
		`{}`, `{"batch":"run","sources":[]}`, `{"batch":"run","sources":[0]}`,
		`{"batch":"run","sources":[1,1]}`, `{"batch":"run","sources":[3]}`,
		`{"batch":"run","sources":[[1]]}`, `{"batch":"run","sources":[null]}`,
		`{"batch":"run","sources":[1],"mode":"invalid"}`, `{"batch":"run","sources":[1],"mode":""}`,
		`{"batch":"run","sources":[1],"PDF":true}`, `{"batch":"run","sources":[1],"jobs":null}`,
		`{"batch":"run","sources":[1],"passes":6}`, `{"batch":"run","sources":[1],"jobs":0}`,
		`{"batch":"run","sources":[1],"serials":["abc"]}`, `{"batch":"run","sources":[1],"resume":" "}`,
		`{"batch":"../outside","sources":[1]}`, `{"batch":"abc/def","sources":[1]}`,
		`{"batch":"run","sources":[1],"output":"outside"}`,
	} {
		if _, err := s.call("surface_start", json.RawMessage(args)); err == nil {
			t.Errorf("accepted %s", args)
		}
	}
	for _, name := range []string{"recover", "scan", "clone", "smart", "compare", "task_pause", "surface_report"} {
		if _, err := s.call(name, json.RawMessage(`{}`)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	if _, err := s.call("smart", json.RawMessage(`{"sources":[1]}`)); err == nil {
		t.Fatal("queried SMART for an image")
	}
	if err := os.Rename(s.sources[0], s.sources[0]+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.sources[0], make([]byte, 1<<16), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("surface_start", json.RawMessage(`{"batch":"run","sources":[1]}`)); err == nil {
		t.Fatal("accepted replaced source")
	}
	if err := os.Rename(s.root, s.root+".saved"); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(s.root + ".saved")
	if err := os.Mkdir(s.root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("task_list", nil); err == nil {
		t.Fatal("accepted replaced report root")
	}
}

func TestMCPResumeAndOffline(t *testing.T) {
	s := mcpTestSession(t)
	opt := surface.Options{BlockBytes: 4096, MaxErrors: 2, Timeout: time.Second, Mode: "full", Passes: 1}
	dir := filepath.Join(s.root, "original")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r, err := surface.Run(ctx, "HDD-01", s.sources[0], dir, opt, false, surface.Hooks{Block: func(surface.Anomaly) error {
		cancel()
		return nil
	}})
	if err != nil || r.Status != "cancelled" {
		t.Fatal(r, err)
	}
	if _, err := s.call("surface_start", json.RawMessage(`{"batch":"next","sources":[2],"resume":"original/progress.json"}`)); err == nil {
		t.Fatal("accepted wrong source")
	}
	var launches int
	s.startTask = func(args []string) (any, error) {
		launches++
		plan, err := parseBatch(false, args)
		if err != nil {
			return nil, err
		}
		return surfacebatch.Run(t.Context(), *plan)
	}
	b, err := s.call("surface_start", json.RawMessage(`{"batch":"next","sources":[1],"resume":"original/progress.json"}`))
	if err != nil || launches != 1 || b.(*surfacebatch.Batch).Status != "complete" || !b.(*surfacebatch.Batch).Items[0].FullRead {
		t.Fatalf("resume: %v %v", b, err)
	}
	if err := os.Remove(s.sources[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("surface_report", json.RawMessage(`{"batch":"offline","results":["next/001/result.json"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.call("compare", json.RawMessage(`{"results":["next/001/result.json","offline/001/result.json"]}`)); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"grade", "task_status", "task_list"} {
		args := map[string]string{"grade": `{"results":["offline/001/result.json"]}`, "task_status": `{"batch":"offline"}`, "task_list": `{}`}[action]
		if _, err := s.call(action, json.RawMessage(args)); err != nil {
			t.Fatal(action, err)
		}
	}
	if err := os.Symlink(filepath.Join(s.root, "offline", "001", "result.json"), filepath.Join(s.root, "alias.json")); err == nil {
		if _, err := s.call("grade", json.RawMessage(`{"results":["alias.json"]}`)); err == nil {
			t.Fatal("accepted symlink")
		}
	}
	for _, file := range []string{".", "..", "offline", "../outside", "/abs/path"} {
		if _, err := s.call("grade", json.RawMessage(fmt.Sprintf(`{"results":[%q]}`, file))); err == nil {
			t.Fatal(file)
		}
	}
}
