package appcore

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"data-recovery/internal/diag"
	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
	"data-recovery/internal/surfaceimport"
)

type SurfaceHistoryItem struct {
	Directory   string `json:"directory"`
	ResultPath  string `json:"resultPath,omitempty"`
	Source      string `json:"source"`
	Serial      string `json:"serial,omitempty"`
	Grade       string `json:"grade,omitempty"`
	Status      string `json:"status"`
	Modified    int64  `json:"modified"`
	Screenshots bool   `json:"screenshots"`
	External    bool   `json:"external"`
	Report      string `json:"report,omitempty"`
	PDF         string `json:"pdf,omitempty"`
}

// No mkdir or write probes on page load. Only the actual scan may create a
// batch directory, after checking separation from every device.
func (a *App) SurfaceReportLocations() map[string]string {
	dirs := map[string]string{}
	add := func(key, path string) {
		if fi, err := os.Stat(path); err == nil && fi.IsDir() && filepath.IsAbs(path) {
			dirs[key] = path
		}
	}
	desktop := diag.ResolveDefaultExportDir()
	home, _ := os.UserHomeDir()
	if desktop != home {
		add("desktop", desktop)
	}
	add("documents", diag.DocumentsDir())
	if exe, err := os.Executable(); err == nil {
		add("install", filepath.Dir(exe))
	}
	return dirs
}

func plainDirectory(dir string) bool {
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func historyResult(dir string) (SurfaceHistoryItem, bool) {
	path := filepath.Join(dir, "result.json")
	r, err := surface.Load(path)
	if err != nil {
		return SurfaceHistoryItem{}, false
	}
	info, err := os.Lstat(path)
	if err != nil {
		return SurfaceHistoryItem{}, false
	}
	row := SurfaceHistoryItem{Directory: dir, ResultPath: path, Source: r.Source, Grade: r.Grade.Level, Status: r.Status, Modified: info.ModTime().UnixMilli()}
	if r.Before != nil {
		row.Serial = r.Before.Serial
	}
	name := "report"
	if surfaceFile(dir, illustratedName+".html") != "" {
		name = illustratedName
		row.Screenshots = true
	}
	row.Report = surfaceFile(dir, name+".html")
	row.PDF = surfaceFile(dir, name+".pdf")
	return row, true
}

// Listing imports reads metadata only. Never use a path embedded in the index.
func historyImport(dir string) (SurfaceHistoryItem, bool) {
	path := surfaceFile(dir, "index.json")
	if path == "" {
		return SurfaceHistoryItem{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return SurfaceHistoryItem{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() > 16<<20 {
		return SurfaceHistoryItem{}, false
	}
	var meta struct {
		Schema, Status string
		Items          []struct{ Screenshot *struct{} }
	}
	if json.NewDecoder(io.LimitReader(f, 16<<20)).Decode(&meta) != nil || meta.Schema != "data-recovery.external/v1" || len(meta.Items) == 0 || len(meta.Items) > 256 {
		return SurfaceHistoryItem{}, false
	}
	row := SurfaceHistoryItem{Directory: dir, External: true, Source: "HD Tune / Victoria", Status: meta.Status, Modified: fi.ModTime().UnixMilli(), Report: surfaceFile(dir, "summary.html"), PDF: surfaceFile(dir, "summary.pdf")}
	for _, item := range meta.Items {
		if item.Screenshot != nil {
			row.Screenshots = true
			break
		}
	}
	return row, true
}

func historyChildren(dir string) ([]os.DirEntry, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(8192)
	if err != nil && err != io.EOF {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(b.Name(), a.Name()) })
	return entries, nil
}

// Limit discovery to the chosen location, desktop-created report directories
// and their numbered slots. Never recurse into arbitrary user folders.
func (a *App) ListSurfaceHistory(parent string) ([]SurfaceHistoryItem, error) {
	if !filepath.IsAbs(parent) || disk.IsDevicePath(parent) || !plainDirectory(parent) {
		return nil, errors.New("报告目录不可用，请重新选择")
	}
	rows := make([]SurfaceHistoryItem, 0)
	const limit = 256
	read := func(dir string) {
		if r, ok := historyResult(dir); ok {
			rows = append(rows, r)
			return
		}
		if surfaceFile(dir, "plan.json") == "" {
			if surfaceFile(dir, "index.json") == "" {
				return
			}
			if r, ok := historyImport(dir); ok {
				rows = append(rows, r)
				return
			}
		}
		entries, err := historyChildren(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if len(rows) >= limit {
				break
			}
			name := entry.Name()
			if len(name) != 3 || strings.Trim(name, "0123456789") != "" || !entry.IsDir() {
				continue
			}
			child := filepath.Join(dir, name)
			if plainDirectory(child) {
				if r, ok := historyResult(child); ok {
					rows = append(rows, r)
				}
			}
		}
	}
	read(parent)
	entries, err := historyChildren(parent)
	if err != nil {
		return nil, err
	}
	// A random export suffix or a "surface-import-" prefix says nothing
	// about recency. Prioritize recently modified folders before limiting I/O.
	type candidate struct {
		path     string
		modified int64
	}
	var candidates []candidate
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "surface-") {
			continue
		}
		if info, e := entry.Info(); e == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			candidates = append(candidates, candidate{filepath.Join(parent, entry.Name()), info.ModTime().UnixMilli()})
		}
	}
	slices.SortStableFunc(candidates, func(a, b candidate) int { return cmp.Compare(b.modified, a.modified) })
	for _, c := range candidates[:min(len(candidates), 512)] {
		if len(rows) >= limit {
			break
		}
		if plainDirectory(c.path) {
			read(c.path)
		}
	}
	slices.SortStableFunc(rows, func(a, b SurfaceHistoryItem) int { return cmp.Compare(b.Modified, a.Modified) })
	return rows, nil
}

func (a *App) OpenArchivedSurfaceImport(dir, pin string, pdf bool) error {
	if !filepath.IsAbs(dir) || pin == "" {
		return errors.New("缺少导入时的校验摘要，请定位原记录")
	}
	check, err := surfaceimport.Verify(dir, pin)
	if err != nil {
		return err
	}
	if !check.Intact || !check.Pinned {
		return errors.New("导入记录核验未通过")
	}
	name := "summary.html"
	if pdf {
		name = "summary.pdf"
	}
	path := surfaceFile(dir, name)
	if path == "" {
		return errors.New("报告文件不存在")
	}
	return a.OpenFolder(path)
}
