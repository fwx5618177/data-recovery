package windowcapture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"data-recovery/internal/storageplan"
	"golang.org/x/text/encoding/unicode"
)

const (
	hdInfoFixture = "HD Tune Pro: DEMO-Drive Information\r\nSerial number : DISK0001\r\n"
	hdScanFixture = "HD Tune Pro: DEMO-Drive Error Scan\r\nSerial number : DISK0001\r\nScanned data : 3999 GB\r\nDamaged Blocks : 0.0 %\r\nElapsed Time : 7:46:17\r\n"
	hdPID         = 4321
)

func hdHash(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// Only the freshly created output directory is real. No process, drive,
// PowerShell script, or capture session is opened by this host.
type fakeHDHost struct {
	t                          *testing.T
	root                       *os.Root
	info, log                  []byte
	window                     *Operation
	exited                     chan struct{}
	occupied, failAt, exitAt   string
	calls, probeArgs, scanArgs []string
	requests                   []Request
	disks                      int
	cancelAfterProbe           context.CancelFunc
}

func hdFixture(t *testing.T) (HDTuneRequest, map[string]any, string) {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "reports")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	out, binding, err := storageplan.PreviewDestination(filepath.Join(parent, "Test & report"))
	if err != nil {
		t.Fatal(err)
	}
	r := HDTuneRequest{
		Executable: filepath.Join(filepath.Dir(out), "HDTunePro.exe"), SHA256: hdHash([]byte("synthetic HD Tune fixture")), Serial: "DISK0001",
		Drive: 2, Physical: 13, Output: out, Count: 3, Interval: 30, Wait: 180, PDF: true,
	}
	identity := map[string]any{"tool": "HDTune", "fileVersion": "6.10.0.0", "executable": r.Executable, "executableSHA256": r.SHA256}
	return r, identity, binding
}

func hdJob(t *testing.T, quick bool) (*HDTuneResult, *fakeHDHost) {
	t.Helper()
	r, identity, binding := hdFixture(t)
	r.Quick = quick
	job, err := r.preview(identity, binding)
	if err != nil {
		t.Fatal(err)
	}
	window := &Operation{
		Action: "capture", Schema: "data-recovery.capture-operation/v1", Status: "preview", Approval: hdHash([]byte("window approval")),
		Plan: map[string]any{"tool": "HDTune", "processId": hdPID, "executable": r.Executable, "executableSHA256": r.SHA256, "expectedSerial": r.Serial, "ownedExport": true, "finalFrame": true},
	}
	return job, &fakeHDHost{t: t, info: []byte(hdInfoFixture), log: []byte(hdScanFixture), window: window, exited: make(chan struct{})}
}

func (h *fakeHDHost) step(name string) error {
	h.calls = append(h.calls, name)
	if h.exitAt == name {
		close(h.exited)
	}
	if h.failAt == name {
		return errors.New("synthetic failure at " + name)
	}
	return nil
}

func (h *fakeHDHost) checkDisk(ctx context.Context) error {
	h.disks++
	if err := h.step(fmt.Sprintf("disk%d", h.disks)); err != nil {
		return err
	}
	if h.disks == 2 && h.cancelAfterProbe != nil {
		h.cancelAfterProbe()
		return nil
	}
	return ctx.Err()
}

func (h *fakeHDHost) lockOutput(root *os.Root) error {
	h.root = root
	return h.step("lock")
}

func (h *fakeHDHost) probe(_ context.Context, args []string) error {
	h.probeArgs = slices.Clone(args)
	if err := h.step("probe"); err != nil {
		return err
	}
	if h.occupied != "" {
		if err := h.root.WriteFile(h.occupied, []byte("old data"), 0600); err != nil {
			h.t.Fatal(err)
		}
	}
	if h.info == nil {
		return nil
	}
	return h.root.WriteFile("device-info.txt", h.info, 0600)
}

func (h *fakeHDHost) start(args []string) (int, <-chan struct{}, error) {
	h.scanArgs = slices.Clone(args)
	return hdPID, h.exited, h.step("start")
}

func (h *fakeHDHost) capture(_ context.Context, r Request, approval string) (*Operation, error) {
	h.requests = append(h.requests, r)
	if len(h.requests) == 1 {
		if approval != "" {
			h.t.Fatal("window approval was used before window preview")
		}
		return h.window, h.step("window")
	}
	if approval == "" || approval != h.window.Approval || len(h.requests) != 2 {
		h.t.Fatal("capture did not use the reviewed window approval once")
	}
	if err := h.step("capture"); err != nil {
		return nil, err
	}
	if h.log != nil {
		if err := h.root.WriteFile("error-scan.txt", h.log, 0600); err != nil {
			h.t.Fatal(err)
		}
	}
	if h.failAt == "infoChanged" {
		if err := h.root.WriteFile("device-info.txt", append(h.info, '\n'), 0600); err != nil {
			h.t.Fatal(err)
		}
	}
	op := *h.window
	op.Status = "captured"
	op.LogSHA256 = hdHash(h.log)
	if h.failAt == "logHash" {
		op.LogSHA256 = hdHash([]byte("other log"))
	}
	return &op, nil
}

var hdStages = []string{"disk1", "lock", "probe", "disk2", "start", "window", "capture", "disk3"}

func (h *fakeHDHost) requireStages(last string) {
	h.t.Helper()
	want := hdStages[:slices.Index(hdStages, last)+1]
	if !slices.Equal(h.calls, want) {
		h.t.Fatalf("host calls %v, want %v", h.calls, want)
	}
}

func TestHDTuneControlledScan(t *testing.T) {
	for _, quick := range []bool{false, true} {
		t.Run(fmt.Sprintf("quick=%v", quick), func(t *testing.T) {
			job, h := hdJob(t, quick)
			p := job.Plan
			raw, err := json.Marshal(p)
			if err != nil || job.Schema != "data-recovery.hdtune/v1" || job.Status != "preview" || job.Approval != hdHash(raw) || !p.FinalFrame {
				t.Fatal("invalid preview", job, err)
			}
			if _, err := os.Lstat(p.Output); !os.IsNotExist(err) {
				t.Fatal("preview created an output")
			}
			if err := job.execute(t.Context(), job.Approval, h); err != nil {
				t.Fatal(err)
			}
			h.requireStages("disk3")
			logPath := filepath.Join(p.Output, "error-scan.txt")
			probe := []string{"/DRIVE:2", "/FUNCTION:Info", "/LOG:" + filepath.Join(p.Output, "device-info.txt"), "/QUIT"}
			scan := []string{"/DRIVE:2", "/FUNCTION:ErrorScan"}
			if quick {
				scan = append(scan, "/QUICKSCAN")
			}
			scan = append(scan, "/LOG:"+logPath, "/START")
			if !slices.Equal(h.probeArgs, probe) || !slices.Equal(h.scanArgs, scan) {
				t.Fatal("unexpected vendor arguments", h.probeArgs, h.scanArgs)
			}
			want := Request{Tool: "HDTune", Expected: p.SHA256, ProcessID: hdPID, Output: filepath.Join(p.Output, "captures"), ImportOutput: filepath.Join(p.Output, "report"),
				Count: 3, Interval: 30, Log: logPath, WaitLog: 180, FinalFrame: true, ownedSerial: "DISK0001", PDF: true}
			if !slices.Equal(h.requests, []Request{want, want}) {
				t.Fatalf("window requests %+v, want %+v twice", h.requests, want)
			}
			if job.Status != "captured" || job.PID != hdPID || job.ProbeSHA256 != hdHash(h.info) || job.LogSHA256 != hdHash(h.log) || job.Capture == nil || job.Capture.LogSHA256 != job.LogSHA256 {
				t.Fatalf("missing or inconsistent evidence: %+v", job)
			}
			if err := job.execute(t.Context(), job.Approval, h); err == nil {
				t.Fatal("replayed executed plan")
			}
			h.requireStages("disk3")
		})
	}
}

func TestHDTunePreviewValidation(t *testing.T) {
	r, id, binding := hdFixture(t)
	for _, version := range []string{"6.00", "6.0.0.0", "6.10", "6.10.0.0"} {
		id["fileVersion"] = version
		if _, err := r.preview(id, binding); err != nil {
			t.Fatalf("%s: %v", version, err)
		}
	}
	for _, version := range []string{"", "5.75", "6.1", "6.10.1.0", "6.100", "6.20", "6.10 beta", "6.10\n6.00"} {
		id["fileVersion"] = version
		if _, err := r.preview(id, binding); err == nil {
			t.Fatalf("accepted unreviewed version %q", version)
		}
	}
	id["fileVersion"] = "6.10"
	for key, other := range map[string]any{"tool": "Victoria", "fileVersion": 6.10, "executable": filepath.Join(r.Output, "HDTunePro.exe"), "executableSHA256": hdHash([]byte("other"))} {
		original := id[key]
		id[key] = other
		if _, err := r.preview(id, binding); err == nil {
			t.Fatal("accepted changed identity", key)
		}
		id[key] = original
	}
	if _, err := r.preview(id, ""); err == nil {
		t.Fatal("accepted missing output binding")
	}
	for name, change := range map[string]func(*HDTuneRequest){
		"exe":          func(q *HDTuneRequest) { q.Executable = filepath.Join(r.Output, "other.exe") },
		"relative":     func(q *HDTuneRequest) { q.Output = "reports" },
		"digest":       func(q *HDTuneRequest) { q.SHA256 = "zz" },
		"physical":     func(q *HDTuneRequest) { q.Physical = -1 },
		"vendor":       func(q *HDTuneRequest) { q.Drive = 65536 },
		"placeholder":  func(q *HDTuneRequest) { q.Serial = "UNKNOWN" },
		"serial":       func(q *HDTuneRequest) { q.Serial = "DISK0001\n" },
		"count":        func(q *HDTuneRequest) { q.Count = 65 },
		"interval":     func(q *HDTuneRequest) { q.Interval = 0 },
		"timeout":      func(q *HDTuneRequest) { q.Wait = 5 },
		"over one day": func(q *HDTuneRequest) { q.Count, q.Interval = 26, 3600 },
	} {
		bad := r
		change(&bad)
		if _, err := bad.preview(id, binding); err == nil {
			t.Error("accepted invalid", name)
		}
	}
	r.Count, r.Interval = 25, 3600
	if _, err := r.preview(id, binding); err != nil {
		t.Fatal("one day should be allowed", err)
	}
}

func TestHDTuneApproval(t *testing.T) {
	for name, change := range map[string]func(*hdPlan){
		"physical":    func(p *hdPlan) { p.Physical++ },
		"drive":       func(p *hdPlan) { p.Drive++ },
		"serial":      func(p *hdPlan) { p.Serial = "DISK0002" },
		"quick":       func(p *hdPlan) { p.Quick = true },
		"schedule":    func(p *hdPlan) { p.Interval++ },
		"pdf":         func(p *hdPlan) { p.PDF = false },
		"binding":     func(p *hdPlan) { p.Binding = hdHash([]byte("another parent")) },
		"identity":    func(p *hdPlan) { p.Identity["fileVersion"] = "6.00" },
		"probe":       func(p *hdPlan) { p.Probe[0] = "/DRIVE:4" },
		"scan":        func(p *hdPlan) { p.Scan[0] = "/DRIVE:4" },
		"capture":     func(p *hdPlan) { p.Capture = p.Report },
		"final frame": func(p *hdPlan) { p.FinalFrame = false },
	} {
		t.Run(name, func(t *testing.T) {
			job, h := hdJob(t, false)
			change(&job.Plan)
			if err := job.execute(t.Context(), job.Approval, h); err == nil || len(h.calls) != 0 {
				t.Fatal("approval survived a plan change", h.calls)
			}
		})
	}
	job, h := hdJob(t, false)
	for _, approval := range []string{"", hdHash([]byte("unrelated approval"))} {
		if err := job.execute(t.Context(), approval, h); err == nil || len(h.calls) != 0 {
			t.Fatal("accepted unreviewed launch", h.calls)
		}
	}
	parent := filepath.Dir(job.Plan.Output)
	if err := os.Rename(parent, parent+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	h.requireRejected(job, "disk1")
}

func (h *fakeHDHost) requireRejected(job *HDTuneResult, last string) {
	h.t.Helper()
	if err := job.execute(h.t.Context(), job.Approval, h); err == nil || job.Status == "captured" || job.LogSHA256 != "" {
		h.t.Fatalf("unexpected success: %+v", job)
	}
	h.requireStages(last)
}

func TestHDTuneCancellation(t *testing.T) {
	for _, stage := range []string{"before execution", "before scan"} {
		t.Run(stage, func(t *testing.T) {
			job, h := hdJob(t, false)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if stage == "before execution" {
				cancel()
			} else {
				h.cancelAfterProbe = cancel
			}
			if err := job.execute(ctx, job.Approval, h); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation: %v", err)
			}
			if stage == "before execution" {
				if len(h.calls) != 0 {
					t.Fatal("contacted host after cancellation", h.calls)
				}
			} else {
				h.requireStages("disk2")
			}
		})
	}
}

func TestHDTuneFailsClosed(t *testing.T) {
	for _, stage := range []string{"disk1", "lock", "probe", "disk2", "start", "capture", "disk3"} {
		t.Run("failed "+stage, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.failAt = stage
			h.requireRejected(job, stage)
		})
	}
	for _, stage := range []string{"start", "window", "capture", "disk3"} {
		t.Run("PID exited at "+stage, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.exitAt = stage
			h.requireRejected(job, stage)
		})
	}
	t.Run("PID exited waiting for window", func(t *testing.T) {
		job, h := hdJob(t, false)
		h.exitAt, h.failAt = "window", "window"
		h.requireRejected(job, "window")
	})
	for _, name := range []string{"error-scan.txt", "captures", "report"} {
		t.Run("already exists "+name, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.occupied = name
			h.requireRejected(job, "disk2")
		})
	}
	for key, other := range map[string]any{"executable": "other", "expectedSerial": "DISK0002", "ownedExport": false, "finalFrame": false} {
		t.Run("window "+key, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.window.Plan[key] = other
			h.requireRejected(job, "window")
		})
	}
}

func TestHDTuneInfo(t *testing.T) {
	for _, encoding := range []unicode.Endianness{unicode.LittleEndian, unicode.BigEndian} {
		job, h := hdJob(t, false)
		info, err := unicode.UTF16(encoding, unicode.UseBOM).NewEncoder().Bytes([]byte("HD Tune Pro 6.10: DEMO-Drive Information\r\n序列号：DISK0001\r\n"))
		if err != nil {
			t.Fatal(err)
		}
		h.info = info
		if err := job.execute(t.Context(), job.Approval, h); err != nil || job.ProbeSHA256 != hdHash(info) {
			t.Fatal("failed to bind original UTF-16 Info bytes", err)
		}
	}
	for name, raw := range map[string][]byte{
		"missing":       nil,
		"over limit":    []byte(hdInfoFixture + strings.Repeat(" ", 1<<20)),
		"no header":     []byte("Serial : DISK0001"),
		"no serial":     []byte("HD Tune Pro: DISK0001"),
		"wrong disk":    []byte(strings.ReplaceAll(hdInfoFixture, "DISK0001", "DISK0002")),
		"wrong case":    []byte(strings.ReplaceAll(hdInfoFixture, "DISK0001", "disk0001")),
		"duplicate":     []byte(hdInfoFixture + "SN: DISK0001"),
		"ambiguous":     []byte(hdInfoFixture + "S/N: DISK0002"),
		"NUL":           []byte(hdInfoFixture + "\x00"),
		"invalid UTF-8": []byte(hdInfoFixture + "\xff"),
	} {
		t.Run(name, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.info = raw
			h.requireRejected(job, "probe")
		})
	}
}

func TestHDTuneEvidence(t *testing.T) {
	for _, what := range []string{"logHash", "infoChanged"} {
		t.Run(what, func(t *testing.T) {
			job, h := hdJob(t, false)
			h.failAt = what
			h.requireRejected(job, "disk3")
		})
	}
	for name, log := range map[string]string{
		"missing":          "",
		"unexpected":       "unrecognized text",
		"serial":           strings.ReplaceAll(hdScanFixture, "DISK0001", "DISK0002"),
		"no damage metric": strings.ReplaceAll(hdScanFixture, "Damaged Blocks : 0.0 %", "Progress : 100 %"),
		"incomplete":       hdScanFixture + "Progress : 40 %\r\n",
		"conflict":         hdScanFixture + "Progress : 100 %\r\nScan interrupted\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			job, h := hdJob(t, false)
			if log == "" {
				h.log = nil
			} else {
				h.log = []byte(log)
			}
			h.requireRejected(job, "disk3")
		})
	}
}
