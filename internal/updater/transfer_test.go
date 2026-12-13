package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func testPendingPayload(t *testing.T, product, platform, name string, raw []byte) Pending {
	t.Helper()
	isolateConfig(t)
	const version = "v9.8.7"
	dir, err := PackageDir(product, version)
	if err != nil {
		t.Fatal(err)
	}
	return Pending{Product: product, OS: platform, Arch: "amd64", Version: version, AssetName: name, BinaryPath: filepath.Join(dir, name), URL: "https://example.invalid/package", SizeBytes: int64(len(raw)), SHA256: testPayloadHash(raw)}
}

func TestPayloadResumeTLS(t *testing.T) {
	raw := bytes.Repeat([]byte("authenticated release\n"), 5000)
	const count = 1999
	p := testPendingPayload(t, "desktop", "linux", "DataRecovery", raw)
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("no explicit identity encoding")
		}
		switch requests.Add(1) {
		case 1:
			w.Header().Set("Content-Length", fmt.Sprint(len(raw)))
			_, _ = w.Write(raw[:count])
		case 2:
			if r.Header.Get("Range") != "bytes=1999-" {
				t.Error("did not resume exact prefix", r.Header)
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", count, len(raw)-1, len(raw)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(raw[count:])
		default:
			t.Error("unexpected request")
		}
	}))
	defer server.Close()
	p.URL = server.URL
	part := filepath.Join(filepath.Dir(p.BinaryPath), ".partial-"+p.SHA256)
	if err := fetchPackage(t.Context(), p, nil, server.Client().Transport); err == nil {
		t.Fatal("short transfer accepted")
	}
	testPayloadAbsent(t, p.BinaryPath)
	if !bytes.Equal(testPayloadRead(t, part), raw[:count]) {
		t.Fatal("incorrect prefix")
	}
	var progress []DownloadProgress
	if err := fetchPackage(t.Context(), p, func(v DownloadProgress) { progress = append(progress, v) }, server.Client().Transport); err != nil {
		t.Fatal(err)
	}
	if len(progress) < 2 || progress[0].BytesDone != count || progress[len(progress)-1].BytesDone != p.SizeBytes {
		t.Fatal(progress)
	}
	if !bytes.Equal(testPayloadRead(t, p.BinaryPath), raw) {
		t.Fatal("wrong package")
	}
	testPayloadAbsent(t, part)
	if err := fetchPackage(t.Context(), p, nil, server.Client().Transport); err == nil {
		t.Fatal("replaced a pre-existing package")
	}
}

type payloadHTTP func(*http.Request) *http.Response

func (do payloadHTTP) RoundTrip(req *http.Request) (*http.Response, error) { return do(req), nil }
func payloadResponse(status int, b []byte) *http.Response {
	w := httptest.NewRecorder()
	w.WriteHeader(status)
	_, _ = w.Write(b)
	return w.Result()
}

func TestPayloadRejectsUntrustedResponse(t *testing.T) {
	data := []byte("release payload")
	for _, failure := range []string{"http", "origin", "redirect credentials", "redirect port", "initial redirect", "partial", "bad digest", "truncated", "oversize", "encoding", "wrong length", "malformed size", "malformed hash", "other file", "escaped cache", "cancel"} {
		t.Run(failure, func(t *testing.T) {
			p := testPendingPayload(t, "desktop", "windows", "test.exe", data)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			offline := false
			switch failure {
			case "malformed size":
				p.SizeBytes = maxPayloadBytes + 1
				offline = true
			case "malformed hash":
				p.SHA256 = "bad"
				offline = true
			case "initial redirect":
				p.URL = "http://example.invalid/asset"
				offline = true
			case "escaped cache":
				p.BinaryPath = filepath.Join(t.TempDir(), p.AssetName)
				offline = true
			case "cancel":
				cancel()
				offline = true
			}
			requests := 0
			err := fetchPackage(ctx, p, nil, payloadHTTP(func(req *http.Request) *http.Response {
				requests++
				if offline || requests > 1 {
					t.Fatal("unexpected request")
				}
				switch failure {
				case "bad digest":
					return payloadResponse(200, bytes.Repeat([]byte{1}, len(data)))
				case "truncated":
					return payloadResponse(200, data[1:])
				case "oversize":
					return payloadResponse(200, append(bytes.Clone(data), 0))
				case "partial":
					return payloadResponse(206, data)
				case "encoding":
					r := payloadResponse(200, data)
					r.Header.Set("Content-Encoding", "gzip")
					return r
				case "wrong length":
					r := payloadResponse(200, data)
					r.ContentLength++
					return r
				case "other file":
					testPayloadWrite(t, p.BinaryPath, []byte("occupied"))
					return payloadResponse(200, data)
				}
				r := payloadResponse(302, nil)
				r.Header.Set("Location", map[string]string{"http": "http://example.invalid", "origin": "https://other.invalid", "redirect credentials": "https://user@example.invalid", "redirect port": "https://example.invalid:9999"}[failure])
				return r
			}))
			if err == nil {
				t.Fatal("accepted unsafe response")
			}
			if failure == "other file" {
				if string(testPayloadRead(t, p.BinaryPath)) != "occupied" {
					t.Fatal("overwrote concurrent file")
				}
			} else {
				testPayloadAbsent(t, p.BinaryPath)
			}
		})
	}
}

func TestPayloadRangeRetryAndPinnedRedirect(t *testing.T) {
	body := []byte("new release")
	for _, mode := range []string{"ignored", "malformed", "corrupt prefix"} {
		t.Run(mode, func(t *testing.T) {
			p := testPendingPayload(t, "cli", "linux", "disk-cli.zip", body)
			p.URL = "https://github.com/owner/project/releases/download/v9.8.7/disk-cli.zip"
			part := filepath.Join(filepath.Dir(p.BinaryPath), ".partial-"+p.SHA256)
			testPayloadWrite(t, part, []byte("OLD"))
			calls := 0
			err := fetchPackage(t.Context(), p, nil, payloadHTTP(func(req *http.Request) *http.Response {
				if req.URL.Host == "github.com" {
					r := payloadResponse(302, nil)
					r.Header.Set("Location", "https://release-assets.githubusercontent.com/asset?temporary=1")
					return r
				}
				calls++
				if req.Header.Get("Referer") != "" {
					t.Error("referer on asset CDN")
				}
				if calls == 1 {
					if req.Header.Get("Range") != "bytes=3-" {
						t.Fatal("missing range")
					}
					if mode == "ignored" {
						return payloadResponse(200, body)
					}
					r := payloadResponse(206, body[3:])
					if mode == "corrupt prefix" {
						r.Header.Set("Content-Range", "bytes 3-10/11")
					}
					return r
				}
				if req.Header.Get("Range") != "" {
					t.Fatal("retry must request full body")
				}
				return payloadResponse(200, body)
			}))
			if err != nil || !bytes.Equal(testPayloadRead(t, p.BinaryPath), body) {
				t.Fatal(err)
			}
			testPayloadAbsent(t, part)
		})
	}
}

func TestPayloadRejectsLinkedPrefix(t *testing.T) {
	for _, kind := range []string{"symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			p := testPendingPayload(t, "desktop", "windows", "app.exe", []byte("release payload"))
			part := filepath.Join(filepath.Dir(p.BinaryPath), ".partial-"+p.SHA256)
			original := part + ".other"
			testPayloadWrite(t, original, []byte("untouched"))
			link := os.Link
			if kind == "symlink" {
				link = os.Symlink
			}
			if err := link(original, part); err != nil {
				t.Skip(err)
			}
			err := fetchPackage(t.Context(), p, nil, payloadHTTP(func(*http.Request) *http.Response { t.Fatal("requested unsafe file"); return nil }))
			if err == nil || string(testPayloadRead(t, original)) != "untouched" {
				t.Fatal("accepted linked prefix")
			}
		})
	}
}

func TestPayloadDeltaOrFull(t *testing.T) {
	base, patch, next, d := deltaFixture(t)
	d.URL = "https://example.invalid/change"
	diff := testPayloadRead(t, patch)
	for _, mode := range []string{"valid", "wrong base", "bad patch", "bad digest", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			p := testPendingPayload(t, "cli", "linux", "disk-cli.zip", next)
			info := d
			p.BasePath, p.Delta = base, &info
			blob := bytes.Clone(diff)
			switch mode {
			case "wrong base":
				info.BaseSHA256 = strings.Repeat("a", 64)
			case "bad patch":
				blob[len(blob)-1] ^= 1
				info.SHA256 = testPayloadHash(blob)
			case "bad digest":
				info.SHA256 = strings.Repeat("0", 64)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls string
			err := fetchPackage(ctx, p, nil, payloadHTTP(func(req *http.Request) *http.Response {
				calls += req.URL.Path
				if req.URL.Path == "/change" {
					if mode == "cancelled" {
						cancel()
					}
					return payloadResponse(200, blob)
				}
				return payloadResponse(200, next)
			}))
			switch mode {
			case "cancelled":
				if !errors.Is(err, context.Canceled) || calls != "/change" {
					t.Fatal(err, calls)
				}
				testPayloadAbsent(t, p.BinaryPath)
				return
			case "valid":
				if calls != "/change" {
					t.Fatal("full fallback on valid patch", calls)
				}
			case "wrong base":
				if calls != "/package" {
					t.Fatal("downloaded useless patch", calls)
				}
			default:
				if calls != "/change/package" {
					t.Fatal("missing fallback", calls)
				}
			}
			if err != nil || !bytes.Equal(testPayloadRead(t, p.BinaryPath), next) {
				t.Fatal("failed update", err)
			}
		})
	}
}
