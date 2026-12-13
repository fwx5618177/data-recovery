package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/surfacebatch"
)

func TestSurfaceAuditCLIAndMCP(t *testing.T) {
	s := mcpTestSession(t)
	dir := filepath.Join(s.root, "batch")
	if _, err := surfacebatch.Run(t.Context(), surfacebatch.Request{
		Root: dir, Prefix: "image", Paths: s.sources[:1], Jobs: 1, Opt: diagnosticOptions(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.sources[0]); err != nil {
		t.Fatal(err)
	}
	v, err := surfaceAuditCommand([]string{dir})
	if err != nil {
		t.Fatal(err)
	}
	r := v.(*surfacebatch.AuditResult)
	if r.Pinned || !r.Intact || len(r.Files) != 9 {
		t.Fatal(r)
	}
	pin := r.Digest
	if v, err = surfaceAuditCommand([]string{"--sha256", strings.ToUpper(pin), dir}); err != nil || !v.(*surfacebatch.AuditResult).Pinned {
		t.Fatal(v, err)
	}
	for _, args := range [][]string{nil, {dir, dir}, {"--sha256", "", dir}, {"--sha256", "bad", dir}, {"--sha256", pin, "--sha256", pin, dir}, {"--sha256", strings.Repeat("1", 64), dir}} {
		if v, err = surfaceAuditCommand(args); v != nil || err == nil {
			t.Fatal(args, v, err)
		}
	}
	args := json.RawMessage(fmt.Sprintf(`{"batch":"batch","sha256":%q}`, pin))
	v, err = s.call("surface_audit", args)
	if err != nil || v.(object)["digest"] != pin || v.(object)["fileCount"] != len(r.Files) {
		t.Fatal(v, err)
	}
	b, err := json.Marshal(v)
	if err != nil || strings.Contains(string(b), "result.json") || strings.Contains(string(b), s.root) {
		t.Fatal(string(b), err)
	}
}
