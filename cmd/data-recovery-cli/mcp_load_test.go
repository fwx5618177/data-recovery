package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"data-recovery/internal/volumeload"
)

func TestMCPLoadRequiresBothGrantsAndRequest(t *testing.T) {
	root, inv := t.TempDir(), t.TempDir()
	for _, flags := range [][]string{
		{"--allow-load"},
		{"--inventory", inv, "--allow-load=maybe"},
		{"--inventory", inv, "--allow-load", "--allow-load=false"},
	} {
		if err := (&mcpSession{}).configure(append([]string{"--root", root}, flags...)); err == nil {
			t.Fatal("invalid startup accepted", flags)
		}
	}
	for _, flags := range [][]string{nil, {"--allow-load=false"}, {"--allow-load"}} {
		s := scopedMCP(t, root, append([]string{"--inventory", inv}, flags...)...)
		s.sampleLoad = func(context.Context, []string) []volumeload.Reading {
			t.Fatal("unexpected counter sampling")
			return nil
		}
		for _, args := range []string{`{"directories":[1]}`, `{"directories":[1],"load":false}`} {
			v, err := s.call("storage_summary", json.RawMessage(args))
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := v.(object)["load"]; ok {
				t.Fatal("unsolicited load data")
			}
			if recommendations, ok := v.(object)["recommendations"].([]string); !ok || len(recommendations) == 0 {
				t.Fatal("missing inventory recommendations")
			}
		}
		invalid := []string{
			`{"directories":[1],"load":null}`, `{"directories":[1],"load":"true"}`,
			`{"directories":[1],"load":1}`, `{"directories":[1],"allowLoad":true}`,
			`{"directories":[1],"Load":true}`, `{"directories":[1],"load":true,"device":"bad"}`,
			`{"directories":[0],"load":true}`, `{"directories":[1,1],"load":true}`,
			`{"directories":[1,2],"load":true}`, `{"directories":[],"load":true}`, `{"load":true}`,
		}
		if !s.allowLoad {
			invalid = append(invalid, `{"directories":[1],"load":true}`)
		}
		for _, args := range invalid {
			if _, err := s.call("storage_summary", json.RawMessage(args)); err == nil {
				t.Fatal("invalid or unauthorized call accepted", args)
			}
		}
	}
}

func TestMCPLoadGroupedAndRedacted(t *testing.T) {
	flags := []string{"--allow-load"}
	for range 5 {
		flags = append(flags, "--inventory", t.TempDir())
	}
	s := scopedMCP(t, t.TempDir(), flags...)
	s.initialized = true
	var calls int
	s.sampleLoad = func(_ context.Context, dirs []string) []volumeload.Reading {
		calls++
		if !slices.Equal(dirs, []string{s.inventory[3].path, s.inventory[0].path, s.inventory[2].path, s.inventory[4].path}) {
			t.Fatal("sampler did not receive the requested subset in order", dirs)
		}
		zero, total, busy := 0.0, 42.5, 12.25
		rows := make([]volumeload.Reading, len(dirs))
		for i, dir := range dirs {
			rows[i] = volumeload.Reading{
				Available: true, Directory: dir, Device: "private-device-123", Scope: "private-scope",
				Interface: "NVMe", Reason: "private-error", IntervalMs: 1000,
				ReadBps: &zero, WriteBps: &total, TotalBps: &total, BusyPercent: &busy,
			}
		}
		rows[1].Available = false
		rows[3].Device = "private-device-789"
		rows[3].Interface = "USB private-serial"
		rows[3].ReadBps, rows[3].WriteBps, rows[3].BusyPercent = nil, nil, nil
		return rows
	}
	reply := s.reply(rpcRequest{JSONRPC: "2.0", Method: "tools/call", Params: json.RawMessage(`{"name":"storage_summary","arguments":{"directories":[4,1,3,5],"load":true}}`)})
	b, err := json.Marshal(reply)
	if err != nil || calls != 1 {
		t.Fatal(reply, err, calls)
	}
	for _, marker := range []string{"private-", t.Name(), s.inventory[2].path, `"device"`, `"reason"`, `"scope"`} {
		if strings.Contains(string(b), marker) {
			t.Fatalf("leaked %q via MCP: %s", marker, b)
		}
	}
	rows := reply["result"].(object)["structuredContent"].(object)["data"].(object)["load"].([]mcpLoad)
	if len(rows) != 3 || !slices.Equal(rows[0].Directories, []int{4, 3}) || !rows[0].Available || rows[0].Interface != "NVMe" || rows[0].IntervalMs != 1000 ||
		*rows[0].ReadBps != 0 || *rows[0].WriteBps != 42.5 || *rows[0].TotalBps != 42.5 || *rows[0].BusyPercent != 12.25 {
		t.Fatal("incorrect counter grouping or rates", rows)
	}
	if raw, _ := json.Marshal(rows[1]); string(raw) != `{"directories":[1],"available":false}` {
		t.Fatalf("unexpected unavailable data: %s", raw)
	}
	if raw, _ := json.Marshal(rows[2]); string(raw) != `{"directories":[5],"available":true,"intervalMs":1000,"totalBps":42.5}` {
		t.Fatalf("unexpected partial data: %s", raw)
	}
}

func TestMCPLoadRechecksGrantAfterSampling(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "inventory")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := scopedMCP(t, root, "--inventory", dir, "--allow-load")
	s.sampleLoad = func(_ context.Context, dirs []string) []volumeload.Reading {
		if err := os.Rename(dir, dir+".saved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return []volumeload.Reading{{Directory: dirs[0], Available: true}}
	}
	if v, err := s.call("storage_summary", json.RawMessage(`{"directories":[1],"load":true}`)); err == nil || v != nil {
		t.Fatal("published readings after a directory change", v, err)
	}
}
