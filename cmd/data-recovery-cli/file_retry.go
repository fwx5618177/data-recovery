package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"data-recovery/internal/disk"
	"data-recovery/internal/recovery"
	"data-recovery/internal/safefile"
	"data-recovery/internal/session"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/types"
)

func readFilesManifest(ctx context.Context, path string) (*recovery.Manifest, string, error) {
	b, err := safefile.Read(path, 128<<20)
	if err != nil {
		return nil, "", errors.New("无法读取恢复清单，请提供不超过 128 MiB 的本地普通文件")
	}
	var m recovery.Manifest
	if !utf8.Valid(b) || !validRPCObject(b) || strictJSON(b, &m) != nil || m.SchemaVersion != "1.0" || m.GeneratedAt.IsZero() || len(m.Files) == 0 {
		return nil, "", errors.New("无效的恢复清单")
	}
	sum := recovery.ManifestSummary{Total: len(m.Files)}
	seen := make(map[string]bool, len(m.Files))
	for _, r := range m.Files {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if r == nil || r.FileID == "" || seen[r.FileID] || r.Size < 0 {
			return nil, "", errors.New("恢复清单存在重复或无效记录")
		}
		seen[r.FileID] = true
		switch r.State {
		case recovery.RecoveryStateSuccess:
			sum.Success++
		case recovery.RecoveryStateFailed:
			sum.Failed++
		case recovery.RecoveryStatePartial:
			sum.Partial++
		case recovery.RecoveryStateSkipped:
			sum.Skipped++
			if strings.Contains(r.Message, "重复") {
				sum.Duplicates++
			}
		default:
			return nil, "", errors.New("恢复清单含未知状态")
		}
	}
	if sum != m.Summary {
		return nil, "", errors.New("恢复清单汇总与逐文件状态不符")
	}
	return &m, fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func sameFileTime(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}

// A manifest only chooses IDs. Never read a path, byte range, or filesystem
// mapping from it. Hashes and confidence may have changed during recovery.
func matchManifest(m *recovery.Manifest, s *session.Snapshot) (map[string]*types.RecoveredFile, error) {
	files := make(map[string]*types.RecoveredFile, len(s.Files))
	for _, f := range s.Files {
		files[f.ID] = f
	}
	for _, r := range m.Files {
		f := files[r.FileID]
		if f == nil || r.FileName != f.FileName || r.Extension != f.Extension || r.Category != string(f.Category) ||
			r.Source != f.Source || r.Size != f.Size || r.Offset != f.Offset || r.OffsetHex != fmt.Sprintf("0x%x", f.Offset) ||
			r.OriginalPath != f.OriginalPath || r.IsDeleted != f.IsDeleted || !sameFileTime(r.CreatedTime, f.CreatedTime) || !sameFileTime(r.ModifiedTime, f.ModifiedTime) {
			return nil, errors.New("清单文件 ID 或来源元数据与扫描记录不一致")
		}
	}
	return files, nil
}

func retryReceipt(reportSHA, manifestSHA string, s *session.Snapshot) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("data-recovery.retry-input/v1\x00"+reportSHA+"\x00"+manifestSHA+"\x00"+s.SourceFingerprint+"\x00"+s.DrivePath)))
}

// Use the writer's digest, not a fresh read of a user-writable path. A
// digest must be retained separately and cannot authenticate the publisher.
func recordRetryReceipt(result *recovery.RecoveryResult, meta *session.Snapshot, out map[string]any) {
	if result.ManifestPath == "" || result.ManifestSHA256 == "" {
		return
	}
	out["manifestSHA256"] = result.ManifestSHA256
	if reportSHA, ok := out["reportSHA256"].(string); ok {
		out["retryReceipt"] = retryReceipt(reportSHA, result.ManifestSHA256, meta)
	}
}

func recoveryReport(ctx context.Context, p map[string]string, offset, limit int, out map[string]any) (any, error) {
	m, digest, err := readFilesManifest(ctx, p["manifest"])
	if err != nil {
		return nil, err
	}
	out["manifestSHA256"], out["summary"], out["generatedAt"] = digest, m.Summary, m.GeneratedAt
	filePage(out, m.Files, offset, limit)
	if p["output"] == "" {
		return out, nil
	}
	info, err := targetrecovery.ReadReportDetails(ctx, p["report"])
	if err != nil {
		return nil, err
	}
	if _, err = matchManifest(m, info.Snapshot); err != nil {
		return nil, err
	}
	out["reportSHA256"] = info.SHA256
	return writeFilesExport(ctx, info.Snapshot.DrivePath, p["output"], out, func(w io.Writer) error {
		if _, err := io.WriteString(w, "\ufeff"); err != nil {
			return err
		}
		c := csv.NewWriter(w)
		if err := c.Write([]string{"file_id", "file_name", "category", "size_bytes", "size_human", "state", "output_path", "sha256", "message", "completed_at"}); err != nil {
			return err
		}
		for _, r := range m.Files {
			row := []string{r.FileID, r.FileName, r.Category, strconv.FormatInt(r.Size, 10), r.SizeHuman, string(r.State), r.OutputPath, r.SHA256, r.Message, r.CompletedAt.Format(time.RFC3339Nano)}
			for i, cell := range row {
				text := strings.TrimSpace(cell)
				if len(text) > 0 && strings.ContainsAny(text[:1], "=+-@") || len(cell) > 0 && strings.ContainsAny(cell[:1], "\t\r\n") {
					row[i] = "'" + cell
				}
			}
			if err := c.Write(row); err != nil {
				return err
			}
		}
		c.Flush()
		return c.Error()
	})
}

func retryRecovery(ctx context.Context, p map[string]string, snap *session.Snapshot, out map[string]any) (any, error) {
	m, digest, err := readFilesManifest(ctx, p["manifest"])
	if err != nil {
		return nil, err
	}
	reportSHA := out["reportSHA256"].(string)
	if retryReceipt(reportSHA, digest, snap) != p["receipt"] {
		return nil, errors.New("回执与原扫描报告、恢复清单或来源不一致")
	}
	files, err := matchManifest(m, snap)
	if err != nil {
		return nil, err
	}
	skipped := p["include-skipped"] != ""
	var ids []string
	var selected []*types.RecoveredFile
	for _, r := range m.Files {
		if r.State == recovery.RecoveryStateFailed || r.State == recovery.RecoveryStatePartial || skipped && r.State == recovery.RecoveryStateSkipped {
			f := files[r.FileID]
			ids = append(ids, f.ID)
			selected = append(selected, f)
		}
	}
	if len(ids) == 0 {
		return nil, errNoMatch
	}
	if err = targetrecovery.MatchSource(p["source"], snap.DrivePath); err != nil {
		return nil, err
	}
	dest, binding, err := storageplan.PreviewDestination(p["output"])
	if err != nil {
		return nil, err
	}
	if err = disk.ValidateOutputPath(snap.DrivePath, dest); err != nil {
		return nil, err
	}
	input, err := json.Marshal([]any{"data-recovery.retry/v1", p["receipt"], binding, ids, skipped})
	if err != nil {
		return nil, err
	}
	approval := fmt.Sprintf("%x", sha256.Sum256(input))
	out["ids"], out["selected"], out["output"], out["includeSkipped"] = ids, len(ids), dest, skipped
	out["previousManifestSHA256"], out["approval"] = digest, approval
	if p["approve"] == "" {
		out["status"] = "preview"
		return out, ctx.Err()
	}
	if p["approve"] != approval {
		return nil, errors.New("重试审批与输入、范围或输出目录不符")
	}
	snap.Files = selected
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	if err = engine.RestoreSelection(ctx, snap); err != nil {
		return nil, err
	}
	if err = engine.ValidateRecoveryTarget(dest); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	root, err := newRecoveryRoot(dest, binding)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	result, err := engine.RecoverInto(ctx, ids, root)
	if result != nil {
		recordRetryReceipt(result, snap, out)
		result.Records = nil
		out["manifest"], out["summary"] = result.ManifestPath, result
		if err == nil && (result.Failed > 0 || result.Partial > 0 || result.Skipped > 0) {
			err = errPartial
		}
	}
	if err != nil {
		out["status"], out["error"] = "partial", err.Error()
		if result == nil {
			out["status"] = "failed"
		}
	}
	return out, err
}

func newRecoveryRoot(dest, binding string) (*os.Root, error) {
	created, err := storageplan.CreateDestination(dest, binding)
	if err != nil {
		return nil, err
	}
	defer created.Close()
	// OpenRoot relative to a parent does not retain an absolute Name().
	// The engine needs the absolute name for physical disk checks and the
	// manifest, so verify the absolute handle against the one just created.
	initial, err := created.Stat(".")
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return nil, err
	}

	actual, err := root.Stat(".")
	current, pathErr := os.Lstat(dest)
	if err != nil || pathErr != nil || !os.SameFile(initial, actual) || !os.SameFile(actual, current) {
		root.Close()
		return nil, errors.New("恢复目录已替换")
	}
	return root, nil
}
