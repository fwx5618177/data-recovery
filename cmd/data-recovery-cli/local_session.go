package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	appcore "data-recovery/cmd/data-recovery"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/types"
)

const (
	localSessionSchema = "data-recovery.local-session/v1"
	sessionLineLimit   = 64 << 10
)

// A single reader owns stdin, including the optional first password line.
// Never let an interrupted or unterminated line authorize a write.
func sessionLine(parent context.Context, in *bufio.Reader) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	type response struct {
		raw []byte
		err error
	}
	done := make(chan response)
	go func() {
		b, err := in.ReadSlice('\n')
		select {
		case done <- response{b, err}:
		case <-ctx.Done():
			clear(b)
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		if r.err == io.EOF && len(r.raw) == 0 {
			return nil, io.EOF
		}
		if r.err != nil {
			clear(r.raw)
			return nil, errors.New("需要以换行结束且不超过 64 KiB 的输入")
		}
		return bytes.TrimSuffix(bytes.TrimSuffix(r.raw, []byte("\n")), []byte("\r")), nil
	}
}

func sessionPassword(ctx context.Context, in *bufio.Reader) ([]byte, error) {
	b, err := sessionLine(ctx, in)
	if err != nil {
		return nil, err
	}
	if len(b) == 0 || len(b) > 4096 || bytes.ContainsAny(b, "\x00\r\n") {
		clear(b)
		return nil, errors.New("会话第一行需要 1 到 4096 字节的密码")
	}
	return b, nil
}

type sessionRequest struct {
	Op       string   `json:"op"`
	ID       string   `json:"id"`
	MaxBytes int      `json:"maxBytes"`
	IDs      []string `json:"ids"`
	Output   string   `json:"output"`
	Approval string   `json:"approval"`
}

func parseSessionRequest(b []byte) (sessionRequest, error) {
	var q sessionRequest
	var fields map[string]json.RawMessage
	invalid := errors.New("无效的会话请求，支持 preview、plan、recover、close")
	if !utf8.Valid(b) || !validRPCObject(b) || strictJSON(b, &q) != nil || json.Unmarshal(b, &fields) != nil {
		return q, invalid
	}
	var keys []string
	switch q.Op {
	case "preview":
		if q.ID == "" || q.MaxBytes < 1 || q.MaxBytes > 8<<20 {
			return q, invalid
		}
		keys = []string{"id", "maxBytes"}
	case "plan":
		if len(q.IDs) < 1 || len(q.IDs) > 256 || !filepath.IsAbs(q.Output) {
			return q, invalid
		}
		keys = []string{"ids", "output"}
	case "recover":
		if len(q.Approval) != 64 {
			return q, invalid
		}
		keys = []string{"approval"}
	case "close":
	default:
		return q, invalid
	}
	if fields["op"] == nil || len(fields) != 1+len(keys) {
		return q, invalid
	}
	for _, k := range keys {
		if fields[k] == nil {
			return q, invalid
		}
	}
	return q, nil
}

type sessionSelection struct {
	PlanID  string                 `json:"planID"`
	IDs     []string               `json:"ids"`
	Output  string                 `json:"output"`
	Binding string                 `json:"parentBinding"`
	Files   []*types.RecoveredFile `json:"files"`
	Session string                 `json:"session"`
}

func checkScanDestination(a appcore.LocalTools, name string, p localArgs, dir string) error {
	var source string
	switch name {
	case "ios-scan":
		source = p["source"]
	case "mtp-pull", "ptp-pull", "ios-backup":
		source = p["output"]
	}
	if source != "" {
		sourcePath, err := filepath.Abs(source)
		if err != nil {
			return err
		}
		src, err := localEntry(sourcePath)
		if err != nil || !src.IsDir() {
			return errors.New("无法确认源备份为普通目录")
		}
		for cur := filepath.Dir(dir); ; cur = filepath.Dir(cur) {
			st, e := localEntry(cur)
			if e != nil || !st.IsDir() {
				return errors.New("目标父路径必须都是普通目录")
			}
			if os.SameFile(src, st) {
				return errors.New("恢复目录不能位于源备份内")
			}
			if cur == filepath.Dir(cur) {
				break
			}
		}
	}
	return a.ValidateRecoveryTarget(dir)
}

func serveLocalScan(ctx context.Context, a appcore.LocalTools, name string, p localArgs, in *bufio.Reader, out io.Writer, value any, scanErr error) (any, error) {
	scan := a.GetScanResults()
	if scan == nil {
		return nil, errors.New("缺少活动扫描")
	}
	byID := make(map[string]*types.RecoveredFile, len(scan.Files))
	for _, f := range scan.Files {
		if f == nil || f.ID == "" || byID[f.ID] != nil {
			return nil, errors.New("扫描文件标识缺失或重复")
		}
		byID[f.ID] = f
	}
	id := rand.Text()
	event := func(status string) object {
		return object{"schema": localSessionSchema, "action": name, "session": id, "status": status, "scanPartial": scanErr != nil}
	}
	enc := json.NewEncoder(out)
	ready := event("ready")
	ready["result"] = value
	if err := enc.Encode(ready); err != nil {
		return nil, err
	}
	var pending sessionSelection
	var approval string
	for {
		line, err := sessionLine(ctx, in)
		if err == io.EOF {
			return event("closed"), scanErr
		}
		if err != nil {
			return nil, err
		}
		q, err := parseSessionRequest(line)
		if err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		switch q.Op {
		case "close":
			return event("closed"), scanErr
		case "preview":
			if byID[q.ID] == nil {
				return nil, errors.New("文件不在此次扫描中")
			}
			data, e := a.ReadFilePreview(q.ID, q.MaxBytes)
			if e != nil {
				return nil, e
			}
			v := event("preview")
			v["id"], v["base64"] = q.ID, data
			if err = enc.Encode(v); err != nil {
				return nil, err
			}
		case "plan":
			dir, binding, e := storageplan.PreviewDestination(q.Output)
			if e != nil {
				return nil, e
			}
			if err = checkScanDestination(a, name, p, dir); err != nil {
				return nil, err
			}
			pending = sessionSelection{PlanID: rand.Text(), Session: id, IDs: q.IDs, Output: dir, Binding: binding}
			seen := map[string]bool{}
			for _, key := range q.IDs {
				if seen[key] || byID[key] == nil {
					return nil, errors.New("选择中包含重复或未知的文件 ID")
				}
				pending.Files = append(pending.Files, byID[key])
				seen[key] = true
			}
			raw, e := json.Marshal(pending)
			if e != nil {
				return nil, e
			}
			approval = fmt.Sprintf("%x", sha256.Sum256(raw))
			v := event("plan")
			v["plan"], v["approval"] = pending, approval
			if err = enc.Encode(v); err != nil {
				return nil, err
			}
		case "recover":
			if approval == "" || q.Approval != approval {
				return nil, errors.New("请先核准本会话最新的恢复计划")
			}
			if err = checkScanDestination(a, name, p, pending.Output); err != nil {
				return nil, err
			}
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			root, e := newRecoveryRoot(pending.Output, pending.Binding)
			if e != nil {
				return nil, e
			}
			defer root.Close()
			report, e := a.RecoverSelected(ctx, pending.IDs, root)
			if report == nil {
				return nil, errors.Join(e, errors.New("没有恢复结果"))
			}
			v := event("complete")
			v["summary"], v["manifest"], v["manifestSHA256"] = report, report.ManifestPath, report.ManifestSHA256
			if e != nil || scanErr != nil || report.Partial+report.Failed+report.Skipped != 0 || report.Total != len(pending.IDs) || report.ManifestSHA256 == "" {
				v["status"] = "partial"
				return v, errors.Join(e, errPartial)
			}
			return v, nil
		}
	}
}
