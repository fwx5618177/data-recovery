package cloudpublish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"data-recovery/internal/storageplan"
)

type fetchFixture struct {
	req     FetchRequest
	blobs   map[string][]byte
	publish Report
	remote  http.RoundTripper
}

func newFetchFixture(t *testing.T, threshold int) fetchFixture {
	t.Helper()
	parts, config, receipt := fixtureWithThreshold(t, threshold)
	p, err := Run(t.Context(), parts, config, []byte(password), "")
	if err != nil {
		t.Fatal(err)
	}
	d := filepath.Dir(config)
	f := fetchFixture{req: FetchRequest{Receipt: filepath.Join(d, "receipt.json"), Config: config, Output: filepath.Join(d, "local-destination")}, blobs: map[string][]byte{}}
	targets, err := loadTargets(config)
	if err != nil {
		t.Fatal(err)
	}
	for i, part := range receipt.Parts {
		f.blobs[targets[i].URL+p.Parts[i].Name], err = os.ReadFile(part.Path)
		if err != nil {
			t.Fatal(err)
		}
	}
	f.remote = fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
		index := slices.IndexFunc(targets, func(target target) bool { return target.Host == r.Host })
		b, ok := f.blobs["https://"+r.Host+r.URL.RequestURI()]
		if !ok || index < 0 || r.Method != "GET" || r.Header.Get("Authorization") != envValue(targets[index].AuthEnv) {
			t.Error("unexpected request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = w.Write(b)
	})
	report, err := run(t.Context(), parts, config, []byte(password), p.Approval, f.remote, envValue)
	if err != nil || report.Status != "verified" {
		t.Fatal(report, err)
	}
	f.publish = *report
	f.save(t)
	return f
}

func (f fetchFixture) save(t *testing.T) {
	t.Helper()
	data, err := json.Marshal(f.publish)
	if err != nil {
		t.Fatal(err)
	}
	write(t, f.req.Receipt, data)
}

func (f fetchFixture) approve(t *testing.T) FetchRequest {
	t.Helper()
	result, err := fetch(t.Context(), f.req, route(func(_ *http.Request) (*http.Response, error) {
		t.Fatal("unexpected network during fetch preview")
		return nil, errRemote
	}), func(string) string { t.Fatal("unexpected credentials during fetch preview"); return "" })
	if err != nil || result.Status != "preview" || len(result.Approval) != 64 || result.PublishApproval != f.publish.Approval || result.Approval == f.publish.Approval {
		t.Fatal(result, err)
	}
	if _, err := os.Lstat(f.req.Output); !os.IsNotExist(err) {
		t.Fatal("preview created destination")
	}
	req := f.req
	req.Approval = result.Approval
	req.Password = []byte(password)
	return req
}

func TestFetchAndAuthenticateRoundTrip(t *testing.T) {
	for _, threshold := range []int{3, 2} {
		t.Run(fmt.Sprint(threshold), func(t *testing.T) {
			f := newFetchFixture(t, threshold)
			selected := []int{1, 2, 3}
			if threshold == 2 {
				f.req.Numbers = []int{3, 1}
				selected = []int{1, 3}
			}
			req := f.approve(t)
			result, err := fetch(t.Context(), req, f.remote, func(key string) string {
				if threshold == 2 && key == "DR_DAV_TWO" {
					t.Error("unselected credential requested")
				}
				return envValue(key)
			})
			if err != nil || result.Status != "verified" || len(result.Parts) != threshold || result.ArchiveID != f.publish.ArchiveID {
				t.Fatal(result, err)
			}
			data, _ := json.Marshal(result)
			for _, s := range []string{password, "private-folder", "local-destination", "DR_DAV_", "Bearer"} {
				if bytes.Contains(data, []byte(s)) {
					t.Error("sensitive data in response")
				}
			}
			names, err := os.ReadDir(req.Output)
			if err != nil || len(names) != len(selected) {
				t.Fatal("unexpected local files", err)
			}
			var dirs []string
			for i, n := range selected {
				if result.Parts[i].Number != n || result.Parts[i].Status != "verified" {
					t.Fatal(result)
				}
				dirs = append(dirs, filepath.Join(req.Output, fmt.Sprintf("part-%d", n)))
			}
			dest := filepath.Join(filepath.Dir(req.Output), "plain")
			if _, err := storageplan.Restore(t.Context(), dirs, req.Password, dest); err != nil {
				t.Fatal(err)
			}
			plain, err := os.ReadFile(filepath.Join(dest, "source-001", "confidential.txt"))
			if err != nil || string(plain) != "private-content" {
				t.Fatal("content mismatch", err)
			}
			if _, err := fetch(t.Context(), req, f.remote, envValue); !errors.Is(err, errDestination) {
				t.Fatal("overwrote existing output")
			}
		})
	}
}

func TestFetchApprovalAndInputBoundary(t *testing.T) {
	f := newFetchFixture(t, 2)
	req := f.approve(t)
	fail := func(r FetchRequest) {
		t.Helper()
		_, err := fetch(t.Context(), r, route(func(_ *http.Request) (*http.Response, error) {
			t.Fatal("unexpected network")
			return nil, errRemote
		}), func(string) string { t.Fatal("unexpected credential access"); return "" })
		if err == nil {
			t.Fatal("unsafe request accepted")
		}
		if _, e := os.Lstat(r.Output); !os.IsNotExist(e) {
			t.Fatal("output created", e)
		}
	}
	r := req
	r.Output += "other"
	fail(r)
	r = req
	r.Approval = f.publish.Approval
	fail(r)
	r = req
	r.Numbers = []int{1, 2}
	fail(r)
	r = req
	r.Password = nil
	fail(r)
	for _, numbers := range [][]int{{0, 1}, {1}, {1, 1}, {1, 4}, {1, 2, 3, 1}} {
		r = f.req
		r.Numbers = numbers
		fail(r)
	}
	write(t, req.Config, []byte(strings.Replace(configJSON, "DR_DAV_TWO", "DR_DAV_ELSE", 1)))
	fail(f.req)
	write(t, req.Config, []byte(strings.Replace(configJSON, "archive", "different", 1)))
	fail(f.req)
	write(t, req.Config, []byte(configJSON))
	b, _ := json.Marshal(f.publish)
	for _, v := range []string{
		strings.Replace(string(b), f.publish.Parts[1].Name, "../../unsafe", 1),
		strings.Replace(string(b), f.publish.Parts[0].Name, "https://invalid.example/", 1),
		strings.Replace(string(b), f.publish.Parts[1].SHA256, strings.Repeat("0", 64), 1),
		strings.Replace(string(b), f.publish.Approval, strings.Repeat("0", 64), 1),
		strings.Replace(string(b), `"number":1`, `"number":2`, 1),
		strings.Replace(string(b), `"status":"verified"`, `"status":"preview"`, 1),
		strings.Replace(string(b), `"requiredParts":2`, `"requiredParts":2,"requiredParts":2`, 1),
		strings.Replace(string(b), `"requiredParts":2`, `"url":"https://invalid.example/","requiredParts":2`, 1),
	} {
		write(t, req.Receipt, []byte(v))
		fail(f.req)
	}
	write(t, req.Receipt, append(b, '\n'))
	fail(req) // exact saved receipt bytes changed since preview
	r = req
	r.Numbers = []int{1, 2}
	f.publish.Status = "incomplete"
	f.publish.Parts[2].Status = "unverified"
	f.save(t)
	fail(f.req)
	f.req.Numbers = []int{1, 2}
	ready := f.approve(t)
	result, err := fetch(t.Context(), ready, f.remote, envValue)
	if err != nil || result.Status != "verified" {
		t.Fatal(result, err)
	}
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b cancelOnClose) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}

// A buffered response can be read and hashed in full even after cancellation.
// Cancel at Close so this race does not depend on HTTP transport scheduling.
func TestFetchCancellationOnBodyClose(t *testing.T) {
	f := newFetchFixture(t, 3)
	req := f.approve(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rt := route(func(r *http.Request) (*http.Response, error) {
		resp, err := f.remote.RoundTrip(r)
		if err == nil && r.Host == "two.example" {
			resp.Body = cancelOnClose{resp.Body, cancel}
		}
		return resp, err
	})
	got, err := fetch(ctx, req, rt, envValue)
	if !errors.Is(err, context.Canceled) || got == nil || got.Status != "incomplete" ||
		got.Parts[0].Status != "downloaded" || got.Parts[1].Status != "unverified" || got.Parts[2].Status != "planned" {
		t.Fatal(got, err)
	}
}

func TestFetchRemoteFailuresNeverMarkVerified(t *testing.T) {
	f := newFetchFixture(t, 3)
	for _, numbers := range [][]int{{1, 2}, {2, 3}} {
		q := f.req
		q.Numbers = numbers
		if _, err := Fetch(t.Context(), q); !errors.Is(err, errSelection) {
			t.Fatal("accepted partial v1", err)
		}
	}
	for _, kind := range []string{"truncated", "oversized", "redirect", "missing", "modified", "password", "canceled"} {
		t.Run(kind, func(t *testing.T) {
			trial := f
			trial.req.Output += "-" + kind
			req := trial.approve(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if kind == "password" {
				req.Password = []byte("different-test-password")
			}
			rt := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
				b, ok := f.blobs["https://"+r.Host+r.URL.Path]
				if !ok || r.Method != "GET" {
					t.Error("unexpected redirect or method")
					w.WriteHeader(403)
					return
				}
				if r.Host == "two.example" {
					switch kind {
					case "truncated":
						b = b[:len(b)-1]
					case "oversized":
						w.(http.Flusher).Flush()
						b = append(slices.Clone(b), 0)
					case "redirect":
						http.Redirect(w, r, "https://other.example/secret", http.StatusFound)
						return
					case "missing":
						w.WriteHeader(http.StatusNotFound)
						return
					case "modified":
						b = bytes.Repeat([]byte{'!'}, len(b))
					case "canceled":
						cancel()
					}
				}
				_, _ = w.Write(b)
			})
			result, err := fetch(ctx, req, rt, envValue)
			if err == nil || result == nil || result.Status != "incomplete" || result.Parts[0].Status != "downloaded" {
				t.Fatal(result, err)
			}
			if kind == "password" {
				if !errors.Is(err, errFetched) || result.Parts[2].Status != "downloaded" {
					t.Error(result, err)
				}
			} else if result.Parts[1].Status != "unverified" || result.Parts[2].Status != "planned" {
				t.Error(result, err)
			}
			if kind == "canceled" && !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if kind == "oversized" {
				info, e := os.Stat(filepath.Join(req.Output, "part-2", "archive.dr3"))
				if e != nil || info.Size() > f.publish.Parts[1].Bytes {
					t.Fatal("wrote beyond approved size")
				}
			}
		})
	}
}
