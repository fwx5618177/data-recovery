package surfaceimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"data-recovery/internal/disk"
)

// All field names below are emitted by the embedded capture script. Only
// fixed names derived from an integer are opened, never a path from JSON.
type captureReceipt struct {
	FinalFrame                                                                                        bool
	LogReadyUTC                                                                                       string
	LogCoverage                                                                                       string
	Schema, CaptureIndexSHA256, CLISHA256, LogSHA256, IndexSHA256, HTMLSHA256, PDFSHA256, VerifiedUTC string
	OperatorAssociated                                                                                bool
	InputSHA256                                                                                       []string
	CheckedFiles                                                                                      int
}
type captureSet struct {
	FinalFrame             bool
	LogReadyUTC            string
	LogCoverage            string
	ObservedStableMS       *int64
	Schema, LogSHA256      string
	Count, IntervalSeconds int
	OperatorAssociated     bool
	Entries                []struct{ File, SHA256, Sidecar, SidecarSHA256 string }
}

func readPinned(root *os.Root, name, digest string, maxSize int64, v any) error {
	var buf bytes.Buffer
	h, err := archiveDigest(root, name, maxSize, &buf)
	if err != nil || !strings.EqualFold(h, digest) || json.Unmarshal(buf.Bytes(), v) != nil {
		return fmt.Errorf("%s 原件或摘要校验失败", name)
	}
	return nil
}

// VerifyCapture binds a separately retained receipt to both folders. A
// successful result attests file integrity, never vendor or device identity.
func VerifyCapture(dir, expected, folder, pin string) (*Verification, error) {
	if folder == "" || disk.IsDevicePath(folder) || len(pin) != 64 {
		return nil, errors.New("需要截图目录及独立留存的回执 SHA-256")
	}
	info, err := os.Lstat(filepath.Clean(folder))
	if err != nil || !info.IsDir() {
		return nil, errors.New("请指定普通截图目录")
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st, err := root.Stat(".")
	if err != nil || !os.SameFile(info, st) {
		return nil, errors.New("截图目录发生变化")
	}
	var r captureReceipt
	if err = readPinned(root, "capture-import.json", pin, 1<<20, &r); err != nil {
		return nil, err
	}
	mismatch := errors.New("采集回执、截图索引与归档记录不一致")
	if r.Schema != "data-recovery.capture-import/v1" || len(r.IndexSHA256) != 64 || len(r.CLISHA256) != 64 || expected != "" && !strings.EqualFold(r.IndexSHA256, expected) {
		return nil, mismatch
	}
	var set captureSet
	if err = readPinned(root, "capture-index.json", r.CaptureIndexSHA256, 1<<20, &set); err != nil {
		return nil, err
	}
	if set.Schema != "data-recovery.capture-set/v1" || set.Count < 1 || set.Count > 64 || set.Count != len(set.Entries) || set.IntervalSeconds < 1 || set.IntervalSeconds > 3600 || set.OperatorAssociated != r.OperatorAssociated || set.LogSHA256 != r.LogSHA256 || r.OperatorAssociated != (r.LogSHA256 != "") {
		return nil, mismatch
	}
	// Legacy v1 receipts omit the coverage observation. Never upgrade an
	// interrupted or unreported scan just because its archive is intact.
	if set.LogCoverage != r.LogCoverage || !r.OperatorAssociated && r.LogCoverage != "" {
		return nil, mismatch
	}
	if ms := set.ObservedStableMS; ms != nil && (*ms < 1000 || *ms > 86400000 ||
		set.LogCoverage != "reported-end" && (set.LogCoverage != "unknown" || *ms < 5000)) {
		return nil, mismatch
	}
	if set.FinalFrame != r.FinalFrame || set.LogReadyUTC != r.LogReadyUTC || set.FinalFrame != (set.LogReadyUTC != "") ||
		set.FinalFrame && set.ObservedStableMS == nil {
		return nil, mismatch
	}
	v, err := Verify(dir, r.IndexSHA256)
	if err != nil {
		return v, err
	}
	if v.ImportStatus != "complete" || r.CheckedFiles != v.CheckedFiles {
		return nil, mismatch
	}
	archive, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	var b Batch
	if err = readPinned(archive, "index.json", r.IndexSHA256, maxIndex, &b); err != nil {
		return nil, err
	}
	offset := 0
	if r.OperatorAssociated {
		offset = 1
		if len(b.Items) == 0 || b.Items[0].Screenshot != nil || b.Items[0].SHA256 != r.LogSHA256 ||
			r.LogCoverage != "" && (b.Items[0].Data == nil || b.Items[0].Data.coverage() != r.LogCoverage) {
			return nil, mismatch
		}
	}
	if len(b.Items) != set.Count+offset || len(r.InputSHA256) != len(b.Items) || b.HTMLSHA256 != r.HTMLSHA256 || b.PDFSHA256 != r.PDFSHA256 {
		return nil, mismatch
	}
	for n, it := range b.Items {
		if it.SHA256 != r.InputSHA256[n] {
			return nil, mismatch
		}
	}
	for n, entry := range set.Entries {
		stem := "capture"
		if set.Count > 1 {
			stem = fmt.Sprintf("capture-%03d", n+1)
		}
		it := b.Items[n+offset]
		if entry.File != stem+".png" || entry.Sidecar != stem+".json" || it.SHA256 != entry.SHA256 || it.Screenshot == nil || it.Screenshot.RelatedRecord != offset {
			return nil, mismatch
		}
		var frame struct {
			FinalFrame                                       bool
			LogReadyUTC, LogSHA256, LogCoverage, CapturedUTC string
			Schema, File, SHA256, Method                     string
			Width, Height                                    int
		}
		if err = readPinned(root, stem+".json", entry.SidecarSHA256, 1<<20, &frame); err != nil {
			return nil, err
		}
		if frame.Schema != "data-recovery.capture/v1" || frame.Method != "PrintWindow" || frame.File != entry.File || frame.SHA256 != entry.SHA256 || frame.Width != it.Screenshot.Width || frame.Height != it.Screenshot.Height {
			return nil, mismatch
		}
		if frame.FinalFrame != (set.FinalFrame && n == set.Count-1) {
			return nil, mismatch
		}
		if frame.FinalFrame {
			ready, e := time.Parse(time.RFC3339Nano, frame.LogReadyUTC)
			captured, captureErr := time.Parse(time.RFC3339Nano, frame.CapturedUTC)
			if e != nil || captureErr != nil || captured.Before(ready) || frame.LogReadyUTC != set.LogReadyUTC ||
				frame.LogSHA256 != set.LogSHA256 || frame.LogCoverage != set.LogCoverage {
				return nil, mismatch
			}
		}
		v.check(root, stem+".png", entry.SHA256, 16<<20)
	}
	v.CheckedFiles += set.Count + 2
	v.ReceiptSHA256 = strings.ToLower(pin)
	v.CaptureSHA256 = r.CaptureIndexSHA256
	v.Intact = len(v.Problems) == 0
	v.CaptureVerified = v.Intact
	if !v.Intact {
		return v, errors.New("截图原件核验失败")
	}
	v.CaptureLogSHA256 = r.LogSHA256
	return v, nil
}
