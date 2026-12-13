package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/forensics"
	"data-recovery/internal/safefile"
	"data-recovery/internal/session"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/types"
	"data-recovery/internal/updater"
)

// Unlike a resumable Store, an inspection must never initialize the directory
// or follow a replaced metadata, baseline or log file.
func checkpointView(ctx context.Context, dir string) (*session.Snapshot, error) {
	if dir == "" || disk.IsDevicePath(dir) || remoteFilePath(dir) {
		return nil, errors.New("请指定本地断点目录")
	}
	metaPath := filepath.Join(dir, "session.json")
	raw, err := safefile.Read(metaPath, 64<<20)
	if err != nil {
		return nil, err
	}
	var m struct {
		session.Snapshot
		Generation  string `json:"generation"`
		HasBaseline bool   `json:"hasBaseline"`
		LogBytes    int64  `json:"logBytes"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.Version < 1 || m.Version > 3 ||
		m.LogBytes < 0 || m.CarverResumeOffset < 0 || (m.Mode != "quick" && m.Mode != "full" && m.Mode != "deep") ||
		(!disk.IsDevicePath(m.DrivePath) && (!filepath.IsAbs(m.DrivePath) || remoteFilePath(m.DrivePath))) {
		return nil, errors.New("会话记录无效或版本不兼容")
	}
	if _, err := hex.DecodeString(m.SourceFingerprint); err != nil || m.SourceFingerprint != "" && len(m.SourceFingerprint) != 64 {
		return nil, errors.New("会话指纹无效")
	}
	base := "session"
	if m.Version == 3 {
		if m.Generation == "" || strings.Trim(m.Generation, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			return nil, errors.New("会话标识无效")
		}
		base += "." + m.Generation
		if m.HasBaseline {
			b, err := safefile.Read(filepath.Join(dir, base+".files.json"), 256<<20)
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(b, &m.Files); err != nil {
				return nil, err
			}
		}
	}
	if err := appendCheckpoint(ctx, filepath.Join(dir, base+".log.jsonl"), m.LogBytes, &m.Snapshot); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(m.Files))
	for _, f := range m.Files {
		if f == nil || f.ID == "" || f.Source == "" || seen[f.ID] {
			return nil, errors.New("会话含无效或重复的文件记录")
		}
		seen[f.ID] = true
	}
	if b, err := safefile.Read(metaPath, 64<<20); err != nil || !bytes.Equal(raw, b) {
		return nil, errors.New("检查期间会话发生变化，请重试")
	}
	return &m.Snapshot, ctx.Err()
}

func appendCheckpoint(ctx context.Context, path string, minBytes int64, snap *session.Snapshot) error {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		if minBytes > 0 {
			snap.CarverResumeOffset, snap.Completed = 0, false
		}
		return nil
	}
	if err != nil || !st.Mode().IsRegular() || st.Size() > 256<<20 {
		return errors.New("会话日志无效或超过 256 MiB")
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if cur, e := f.Stat(); e != nil || !os.SameFile(cur, st) {
		return errors.New("会话日志已替换")
	}
	if st.Size() < minBytes {
		snap.CarverResumeOffset, snap.Completed = 0, false
	}
	sc := bufio.NewScanner(io.LimitReader(f, st.Size()))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var file types.RecoveredFile
		if err := json.Unmarshal(sc.Bytes(), &file); err != nil {
			return errors.New("会话日志损坏或仍在写入")
		}
		snap.Files = append(snap.Files, &file)
	}
	if cur, e := os.Lstat(path); e != nil || !os.SameFile(cur, st) || cur.Size() != st.Size() || !cur.ModTime().Equal(st.ModTime()) {
		return errors.New("会话日志在检查期间发生变化")
	}
	return sc.Err()
}

func remoteFilePath(path string) bool {
	return strings.HasPrefix(strings.ReplaceAll(path, `\`, "/"), "//")
}

type filesWriter struct {
	ctx    context.Context
	writer io.Writer
}

func (w filesWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.writer.Write(b)
}

// Explicit output, exclusive creation. On a write failure never delete an
// unverified path, which may now refer to somebody else's file.
func writeFilesExport(ctx context.Context, source, path string, out map[string]any, fn func(io.Writer) error) (any, error) {
	if !disk.IsDevicePath(source) && remoteFilePath(source) || remoteFilePath(path) {
		return nil, errors.New("仅支持本地路径")
	}
	dest, binding, err := storageplan.PreviewDestination(path)
	if err != nil {
		return nil, err
	}
	if err = disk.ValidateOutputPath(source, filepath.Dir(dest)); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(dest))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, cur, e := storageplan.PreviewDestination(dest); e != nil || cur != binding {
		return nil, errors.New("输出父目录已更改")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	name := filepath.Base(dest)
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	b := bufio.NewWriter(filesWriter{ctx, io.MultiWriter(f, h)})
	err = fn(b)
	if err == nil {
		err = b.Flush()
	}
	if err == nil {
		err = f.Sync()
	}
	if err == nil {
		st, e := f.Stat()
		pub, e2 := os.Lstat(dest)
		if e != nil || e2 != nil || !os.SameFile(st, pub) {
			err = errors.New("导出文件已替换")
		}
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return nil, fmt.Errorf("导出未完成，目标可能留有不完整文件: %w", err)
	}
	out["output"], out["sha256"] = dest, hex.EncodeToString(h.Sum(nil))
	return out, nil
}

func exportScanned(ctx context.Context, action string, p map[string]string, snap *session.Snapshot, out map[string]any) (any, error) {
	if len(snap.Files) == 0 {
		return nil, errNoMatch
	}
	if action == "dfxml" {
		return writeFilesExport(ctx, snap.DrivePath, p["output"], out, func(w io.Writer) error {
			return forensics.WriteDFXMLWithSource(w, "DataRecovery", updater.Version, &forensics.SourceInfo{ImageFilename: snap.DrivePath}, snap.Files)
		})
	}
	events := forensics.BuildTimeline(snap.Files)
	found := 0
	for _, e := range events {
		if e.Action == "found" {
			found++
		}
		if p["format"] == "mactime" && (strings.ContainsAny(e.FilePath, "|\r\n") || strings.ContainsAny(e.FileName, "|\r\n")) {
			return nil, errors.New("文件路径含 mactime 分隔符，请选择 --format json")
		}
	}
	out["events"], out["foundAtExportTime"], out["format"] = len(events), found, "json"
	return writeFilesExport(ctx, snap.DrivePath, p["output"], out, func(w io.Writer) error {
		if p["format"] == "mactime" {
			out["format"] = "mactime"
			return forensics.WriteTimelineMACTime(w, events)
		}
		return forensics.WriteTimelineJSON(w, events)
	})
}
