package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Parse source rather than reflecting over one platform's build. A new
// exported binding may not silently disappear from the desktop/CLI audit.
func TestDesktopCLICoverage(t *testing.T) {
	base := filepath.Join("..", "data-recovery")
	paths, err := filepath.Glob(filepath.Join(base, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	methods := map[string]bool{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() {
				continue
			}
			typ := fn.Recv.List[0].Type
			if star, ok := typ.(*ast.StarExpr); ok {
				typ = star.X
			}
			if id, ok := typ.(*ast.Ident); ok && id.Name == "App" {
				methods[fn.Name.Name] = true
			}
		}
	}
	if len(methods) < 100 {
		t.Fatal("incomplete desktop source list")
	}
	raw, err := os.ReadFile("../../CLI-COVERAGE.md")
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	desktop := cliCapabilities()["desktopOnly"].(object)
	exclusive := map[string]string{}
	for group, name := range map[string]string{"ui": "界面", "localManagement": "本机管理"} {
		for _, method := range desktop[group].([]string) {
			if exclusive[method] != "" {
				t.Errorf("duplicate desktopOnly method %s", method)
			}
			exclusive[method] = name
		}
	}
	for _, row := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(row, "| ") || strings.HasPrefix(row, "| CLI ") {
			continue
		}
		cols := strings.Split(row, "|")
		if len(cols) != 5 || strings.TrimSpace(cols[3]) == "" {
			t.Fatalf("invalid coverage row: %s", row)
		}
		name := strings.TrimSpace(cols[1])
		category := name
		if name != "界面" && name != "本机管理" {
			category = "CLI"
			args := strings.Fields(name)
			if len(args) == 0 || !slices.Contains(commandNames, args[0]) {
				t.Errorf("unknown command %q", name)
				continue
			}
			if _, ok := commandHelp(args[0], append(args[1:], "--help")); !ok {
				t.Errorf("unknown subcommand %q", name)
			}
		}
		for _, method := range strings.Fields(cols[2]) {
			if !methods[method] {
				t.Errorf("missing or duplicate desktop method %s", method)
			}
			if category == "CLI" && exclusive[method] != "" || category != "CLI" && exclusive[method] != category {
				t.Errorf("incorrect desktopOnly classification for %s", method)
			}
			delete(exclusive, method)
			delete(methods, method)
			counts[category]++
		}
	}
	for name := range methods {
		t.Errorf("map %s in CLI-COVERAGE.md", name)
	}
	if len(exclusive) > 0 {
		t.Errorf("stale desktop classification: %v", exclusive)
	}
	t.Logf("coverage %v", counts)
}
