package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

// Two separate tar entries deliberately share a name. The session must bind
// the approved ID to the correct instance, not just to an archive pathname.
func sessionAndroidSource(t *testing.T) string {
	t.Helper()
	var backup bytes.Buffer
	backup.WriteString("ANDROID BACKUP\n4\n0\nnone\n")
	tw := tar.NewWriter(&backup)
	for _, body := range []string{"draft report", "annual report"} {
		if err := tw.WriteHeader(&tar.Header{Name: "shared/report.txt", Mode: 0600, Typeflag: tar.TypeReg, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "device.ab")
	if err := os.WriteFile(path, backup.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

type testSessionEvent struct {
	Schema, Action, Status, Session, ID, Approval string
	Base64                                        []byte
	Plan                                          sessionSelection
	Result                                        struct{ Scan types.ScanResult }
}

type testSessionWriter func([]byte) (int, error)

func (write testSessionWriter) Write(p []byte) (int, error) { return write(p) }

// Answer each emitted JSON line synchronously. The production line reader
// still owns stdin, including any buffered bytes after the optional password.
func runAndroidSession(t *testing.T, ctx context.Context, source, first string, next func(testSessionEvent) string) (object, error) {
	t.Helper()
	spec := localSpecs[slices.Index(localNames, "android-scan")]
	args := []string{"--session", "--source", source}
	if first != "" {
		args = append(args, "--password-stdin")
	}
	p, err := spec.parse(args)
	if err != nil {
		t.Fatal(err)
	}
	in := bytes.NewBufferString(first)
	var session string
	issued := map[string]bool{}
	out := testSessionWriter(func(line []byte) (int, error) {
		t.Helper()
		var event testSessionEvent
		if !bytes.HasSuffix(line, []byte("\n")) || bytes.Count(line, []byte("\n")) != 1 || json.Unmarshal(line, &event) != nil || event.Schema != localSessionSchema || event.Action != "android-scan" || event.Session == "" || bytes.Contains(line, []byte("mock-password")) {
			t.Fatal("invalid or sensitive session response")
		}
		if session == "" {
			session = event.Session
			files := event.Result.Scan.Files
			if event.Status != "ready" || len(files) != 2 || files[0].ID == "" || files[1].ID == "" || files[0].ID == files[1].ID {
				t.Fatal("expected two distinct Android entries", event)
			}
		}
		if event.Session != session {
			t.Fatal("changed session")
		}
		if event.Status == "plan" {
			raw, e := json.Marshal(event.Plan)
			if e != nil || event.Plan.Session != session || event.Plan.Binding == "" || event.Plan.PlanID == "" || issued[event.Plan.PlanID] ||
				len(event.Plan.IDs) != len(event.Plan.Files) || event.Approval != fmt.Sprintf("%x", sha256.Sum256(raw)) {
				t.Fatal("unbound approval")
			}
			issued[event.Plan.PlanID] = true
			for i, id := range event.Plan.IDs {
				if event.Plan.Files[i].ID != id {
					t.Fatal("plan mismatch")
				}
			}
			assertSessionAbsent(t, event.Plan.Output)
		}
		in.WriteString(next(event))
		return len(line), nil
	})
	v, err := runLocalIO(ctx, spec, p, in, out)
	if v == nil {
		return nil, err
	}
	result := v.(object)
	if result["session"] != session || result["schema"] != localSessionSchema {
		t.Fatal("terminal event mismatch")
	}
	return result, err
}

func sessionRequestLine(t *testing.T, req object) string {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw) + "\n"
}

func assertSessionAbsent(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		t.Fatal("unexpected output", path, e)
	}
}

func TestLocalSessionAndroidSelection(t *testing.T) {
	source := sessionAndroidSource(t)
	dest := filepath.Join(t.TempDir(), "selected")
	var id string
	done, err := runAndroidSession(t, t.Context(), source, "mock-password\r\n", func(ev testSessionEvent) string {
		switch ev.Status {
		case "ready":
			id = ev.Result.Scan.Files[1].ID
			return sessionRequestLine(t, object{"op": "preview", "id": id, "maxBytes": 4})
		case "preview":
			if ev.ID != id || string(ev.Base64) != "annu" {
				t.Fatal("wrong duplicate selected", ev)
			}
			return sessionRequestLine(t, object{"op": "plan", "ids": []string{id}, "output": dest})
		case "plan":
			// A completed session must end without handling any trailing request.
			line := sessionRequestLine(t, object{"op": "recover", "approval": ev.Approval})
			return line + line
		default:
			t.Fatal("unexpected response", ev.Status)
			return ""
		}
	})
	if err != nil || done["status"] != "complete" || done["scanPartial"] != false {
		t.Fatal(done, err)
	}
	b, err := os.ReadFile(done["manifest"].(string))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != done["manifestSHA256"] {
		t.Fatal("manifest digest", err)
	}
	var manifest recovery.Manifest
	if json.Unmarshal(b, &manifest) != nil || len(manifest.Files) != 1 || manifest.Files[0].FileID != id {
		t.Fatal("unapproved file recovered")
	}
	b, err = os.ReadFile(manifest.Files[0].OutputPath)
	if err != nil || string(b) != "annual report" {
		t.Fatal("wrong restored bytes", err)
	}
}

func TestLocalSessionApprovalBinding(t *testing.T) {
	source := sessionAndroidSource(t)
	for _, scenario := range []string{"previous-session", "older-directory", "repeated-directory", "changed-selection", "parent-replaced", "target-exists", "override-output", "wrong-approval", "unterminated", "cancelled", "eof", "close"} {
		t.Run(scenario, func(t *testing.T) {
			parent := filepath.Join(t.TempDir(), "parent")
			if err := os.Mkdir(parent, 0700); err != nil {
				t.Fatal(err)
			}
			first, second := filepath.Join(parent, "first"), filepath.Join(parent, "second")
			makePlan := func(id, out string) string {
				return sessionRequestLine(t, object{"op": "plan", "ids": []string{id}, "output": out})
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var old, other string
			if scenario == "previous-session" {
				result, e := runAndroidSession(t, ctx, source, "", func(ev testSessionEvent) string {
					if ev.Status == "ready" {
						return makePlan(ev.Result.Scan.Files[0].ID, first)
					}
					old = ev.Approval
					return "{\"op\":\"close\"}\n"
				})
				if e != nil || result["status"] != "closed" || old == "" {
					t.Fatal(result, e)
				}
			}
			plans := 0
			result, e := runAndroidSession(t, ctx, source, "", func(ev testSessionEvent) string {
				if ev.Status == "ready" {
					other = ev.Result.Scan.Files[1].ID
					return makePlan(ev.Result.Scan.Files[0].ID, first)
				}
				if ev.Status != "plan" {
					t.Fatal(ev.Status)
				}
				plans++
				approval := ev.Approval
				switch scenario {
				case "older-directory", "repeated-directory", "changed-selection":
					if plans == 1 {
						old = approval
						if scenario != "changed-selection" {
							return makePlan(ev.Plan.IDs[0], second)
						}
						return makePlan(other, first)
					}
					if scenario == "repeated-directory" && plans == 2 {
						return makePlan(ev.Plan.IDs[0], first)
					}
					fallthrough
				case "previous-session":
					if approval == old {
						t.Fatal("stale approval still active")
					}
					approval = old
				case "parent-replaced":
					if err := os.Rename(parent, parent+"-old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(parent, 0700); err != nil {
						t.Fatal(err)
					}
				case "target-exists":
					if err := os.Mkdir(first, 0700); err != nil {
						t.Fatal(err)
					}
				case "override-output":
					return sessionRequestLine(t, object{"op": "recover", "approval": approval, "output": second})
				case "wrong-approval":
					approval = strings.Repeat("0", 64)
				case "unterminated":
					return strings.TrimSuffix(sessionRequestLine(t, object{"op": "recover", "approval": approval}), "\n")
				case "cancelled":
					cancel()
				case "eof":
					return ""
				case "close":
					return "{\"op\":\"close\"}\n"
				}
				return sessionRequestLine(t, object{"op": "recover", "approval": approval})
			})
			wantPlans := 1
			switch scenario {
			case "changed-selection", "older-directory":
				wantPlans = 2
			case "repeated-directory":
				wantPlans = 3
			}
			if plans != wantPlans {
				t.Fatal("unexpected number of approved plans", plans, wantPlans, e)
			}
			if scenario == "close" || scenario == "eof" {
				if e != nil || result["status"] != "closed" {
					t.Fatal(result, e)
				}
			} else if e == nil || result != nil {
				t.Fatal("unsafe recovery", result, e)
			}
			if scenario == "cancelled" && !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if scenario == "target-exists" {
				if entries, err := os.ReadDir(first); err != nil || len(entries) != 0 {
					t.Fatal(entries, err)
				}
			} else {
				assertSessionAbsent(t, first)
			}
			assertSessionAbsent(t, second)
			if scenario == "parent-replaced" {
				assertSessionAbsent(t, filepath.Join(parent+"-old", "first"))
			}
		})
	}
}
func TestLocalSessionRejectsUnknownIDs(t *testing.T) {
	source := sessionAndroidSource(t)
	dest := filepath.Join(t.TempDir(), "not-approved")
	for _, scenario := range []string{"unknown-preview", "unknown-plan", "duplicate", "empty", "too-many", "no-plan"} {
		t.Run(scenario, func(t *testing.T) {
			ready := false
			result, err := runAndroidSession(t, t.Context(), source, "", func(event testSessionEvent) string {
				if event.Status != "ready" {
					t.Fatal("unsafe session operation", event.Status)
				}
				ready = true
				id := event.Result.Scan.Files[0].ID
				var ids []string
				switch scenario {
				case "unknown-preview":
					return sessionRequestLine(t, object{"op": "preview", "id": "*", "maxBytes": 5})
				case "unknown-plan":
					ids = []string{id, "unknown"}
				case "duplicate":
					ids = []string{id, id}
				case "empty":
					ids = []string{}
				case "too-many":
					ids = slices.Repeat([]string{id}, 257)
				case "no-plan":
					return sessionRequestLine(t, object{"op": "recover", "approval": strings.Repeat("0", 64)})
				}
				return sessionRequestLine(t, object{"op": "plan", "ids": ids, "output": dest})
			})
			if !ready || result != nil || err == nil {
				t.Fatal(result, err)
			}
			assertSessionAbsent(t, dest)
		})
	}
}

func TestLocalSessionRequestShape(t *testing.T) {
	for _, line := range []string{
		`[]`, `{}`, `{"op":"close"}{}`, `{"op":"close","op":"close"}`, `{"op":"close","OP":"close"}`, `{"op":"close","id":null}`,
		`{"op":"preview","id":"file","maxBytes":0}`, `{"op":"preview","id":"file","maxBytes":8388609}`,
		`{"op":"plan","ids":["A"],"output":"relative"}`, `{"op":"recover","approval":"short"}`,
		`{"op":"close","password":"mock-password"}`, `{"op":"delete"}`, "{\"op\":\"\xff\"}",
	} {
		if _, err := parseSessionRequest([]byte(line)); err == nil {
			t.Errorf("unexpectedly accepted %q", line)
		}
	}
}

func TestLocalSessionPasswordLines(t *testing.T) {
	const closeRequest = "{\"op\":\"close\"}"
	for _, password := range []string{"mock-password", "  spaced  ", strings.Repeat("a", 4096)} {
		in := bufio.NewReaderSize(strings.NewReader(password+"\r\n"+closeRequest+"\n"), sessionLineLimit)
		got, err := sessionPassword(t.Context(), in)
		if err != nil || string(got) != password {
			t.Fatal("valid password rejected", err)
		}
		clear(got)
		next, err := sessionLine(t.Context(), in)
		if err != nil || string(next) != closeRequest {
			t.Fatal("password consumed next message", err)
		}
	}
	for _, bad := range []string{"", "\n", "\r\n", "mock-password", "mock-password\rfoo\n", "mock-password\x00\n", strings.Repeat("a", 4097) + "\n", strings.Repeat("a", sessionLineLimit) + "\n"} {
		in := bufio.NewReaderSize(strings.NewReader(bad), sessionLineLimit)
		if v, e := sessionPassword(t.Context(), in); e == nil || v != nil || strings.Contains(e.Error(), "mock-password") {
			t.Fatal("accepted or leaked invalid password")
		}
	}
	source := sessionAndroidSource(t)
	result, err := runAndroidSession(t, t.Context(), source, "mock-password\n"+closeRequest+"\n", func(event testSessionEvent) string { return "" })
	if err != nil || result["status"] != "closed" {
		t.Fatal(result, err)
	}
}

func TestLocalSessionInterruptedInput(t *testing.T) {
	for _, read := range []func(context.Context, *bufio.Reader) ([]byte, error){sessionPassword, sessionLine} {
		reader, writer := io.Pipe()
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
		got, err := read(ctx, bufio.NewReaderSize(reader, sessionLineLimit))
		cancel()
		_ = writer.Close()
		_ = reader.Close()
		if !errors.Is(err, context.DeadlineExceeded) || got != nil {
			t.Fatal("deadline did not interrupt stdin", err)
		}
	}
}

func TestLocalSessionReplacedBackup(t *testing.T) {
	source := sessionAndroidSource(t)
	dest := filepath.Join(t.TempDir(), "restored")
	planned := false
	result, err := runAndroidSession(t, t.Context(), source, "", func(ev testSessionEvent) string {
		if ev.Status == "ready" {
			return sessionRequestLine(t, object{"op": "plan", "output": dest, "ids": []string{ev.Result.Scan.Files[0].ID}})
		}
		if ev.Status != "plan" {
			t.Fatal(ev.Status)
		}
		planned = true
		info, e := os.Stat(source)
		if e != nil {
			t.Fatal(e)
		}
		data, e := os.ReadFile(source)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.Rename(source, source+".old"); e != nil {
			t.Fatal(e)
		}
		data = bytes.Replace(data, []byte("draft report"), []byte("other report"), 1)
		if e = os.WriteFile(source, data, 0600); e != nil {
			t.Fatal(e)
		}
		if e = os.Chtimes(source, info.ModTime(), info.ModTime()); e != nil {
			t.Fatal(e)
		}
		return sessionRequestLine(t, object{"op": "recover", "approval": ev.Approval})
	})
	if !planned || err == nil {
		t.Fatal("stale source recovered", result, err)
	}
	if result != nil {
		summary := result["summary"].(*recovery.RecoveryResult)
		if !errors.Is(err, errPartial) || result["status"] != "partial" || summary.Succeeded != 0 || summary.Failed != 1 || len(summary.Records) != 1 || summary.Records[0].OutputPath != "" {
			t.Fatal("unsafe recovery result", result, err)
		}
	}
}
