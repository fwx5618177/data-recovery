package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/forensics"
	"data-recovery/internal/recovery"
	"data-recovery/internal/updater"
)

// Only the selected output directory is consulted. In particular, never
// resolve originalPath or try to reopen a source device mentioned in a report.
func evidenceCommand(command string, args []string) (any, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || strings.TrimSpace(args[0]) == "" || disk.IsDevicePath(args[0]) {
		return nil, fmt.Errorf("%s 需要一个本地清单文件或取证目录", command)
	}
	input, err := filepath.Abs(args[0])
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(input))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name, err := filepath.Rel(root.Name(), input)
	if err != nil {
		return nil, err
	}
	result := map[string]any{"schema": "data-recovery.evidence/v1", "command": command, "status": "complete"}
	switch command {
	case "evidence-verify":
		v, err := forensics.VerifyDirectory(root, name)
		if err != nil {
			return nil, err
		}
		if len(v.Problems) > 0 {
			return nil, fmt.Errorf("%d 份文件校验未通过，首项错误 %w", len(v.Problems), v.Problems[0])
		}
		result["directory"], result["signatureVerified"], result["files"] = input, v.SignatureVerified, v.Files
		// Certificate chain validation is performed separately by verify.sh.
		result["tsaChainVerified"] = false
		return result, nil
	case "evidence":
		files, err := readRecoveryManifest(root, name)
		if err != nil {
			return nil, err
		}
		c := forensics.Custody{ToolName: "DataRecovery CLI", ToolVersion: updater.Version, StartedAt: time.Now().UTC()}
		dir, err := forensics.WriteEvidenceInRoot(root, c, files)
		if err != nil {
			if dir != "" {
				return nil, fmt.Errorf("取证目录 %s 未完整生成: %w", dir, err)
			}
			return nil, err
		}
		result["files"], result["directory"] = len(files), dir
		result["bundle"] = filepath.Join(dir, "evidence.zip")
		result["report"] = filepath.Join(dir, "evidence_report.html")
		result["signedManifest"] = filepath.Join(dir, "custody.signed.json")
		return result, nil
	default:
		return nil, errors.New("未知取证命令")
	}
}

func readRecoveryManifest(root *os.Root, name string) ([]forensics.CustodyFile, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New("需要本地恢复清单 manifest.json")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, errors.New("清单文件发生变化")
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	var m recovery.Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF || m.SchemaVersion != "1.0" || m.Summary.Total != len(m.Files) {
		return nil, errors.New("恢复清单格式或记录数不正确")
	}
	var files []forensics.CustodyFile
	var counts recovery.ManifestSummary
	for _, entry := range m.Files {
		if entry == nil {
			return nil, errors.New("恢复清单包含空记录")
		}
		switch entry.State {
		case recovery.RecoveryStateFailed:
			counts.Failed++
			continue
		case recovery.RecoveryStateSkipped:
			counts.Skipped++
			continue
		case recovery.RecoveryStateSuccess:
			counts.Success++
		case recovery.RecoveryStatePartial:
			counts.Partial++
		default:
			return nil, errors.New("清单中出现未知恢复状态")
		}
		if entry.OutputPath == "" || disk.IsDevicePath(entry.OutputPath) {
			return nil, errors.New("恢复记录缺少有效输出路径")
		}
		// Legacy relative paths are relative to the original working directory.
		// WriteRecoveryEvidence independently confines the open to this root.
		p, err := filepath.Abs(entry.OutputPath)
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root.Name(), p)
		if err != nil || !filepath.IsLocal(rel) {
			return nil, fmt.Errorf("恢复文件路径不在清单所在目录: %s", entry.OutputPath)
		}
		files = append(files, forensics.CustodyFile{Path: p, SHA256: entry.SHA256})
		if im := entry.Image; im != nil && im.CopyPath != "" {
			copyPath, err := filepath.Abs(im.CopyPath)
			if err != nil || disk.IsDevicePath(im.CopyPath) || filepath.Dir(copyPath) != filepath.Dir(p) || len(im.CopySHA256) != 64 || im.CopyBytes <= 0 {
				return nil, errors.New("图片副本路径或摘要无效")
			}
			files = append(files, forensics.CustodyFile{Path: copyPath, SHA256: im.CopySHA256})
		}
	}
	if len(files) == 0 || counts.Success != m.Summary.Success || counts.Partial != m.Summary.Partial || counts.Failed != m.Summary.Failed || counts.Skipped != m.Summary.Skipped {
		return nil, errors.New("恢复清单没有可校验的文件或汇总与记录不符")
	}
	return files, nil
}
