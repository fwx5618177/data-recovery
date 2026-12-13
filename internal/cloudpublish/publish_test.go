package cloudpublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"data-recovery/internal/storageplan"
)

const (
	configJSON = `{"targets":[
        {"url":"https://one.example/private-folder/","authEnv":"DR_DAV_ONE","createOnly":true},
        {"url":"https://two.example/archive/","authEnv":"DR_DAV_TWO","createOnly":true},
        {"url":"https://three.example/","authEnv":"DR_DAV_THREE","createOnly":true}]}`
	password = "synthetic-test-password"
)

type route func(*http.Request) (*http.Response, error)

func (r route) RoundTrip(q *http.Request) (*http.Response, error) { return r(q) }

// Never resolve or dial the configured example hosts. Pin every connection
// to this process's httptest listener using its own TLS-trusting client.
func fakeDAV(t *testing.T, h http.HandlerFunc) http.RoundTripper {
	t.Helper()
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	u, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatal(err)
	}
	return route(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" {
			t.Error("insecure transport")
		}
		q := r.Clone(r.Context())
		q.Host = r.URL.Host
		q.URL.Host = u.Host
		return ts.Client().Transport.RoundTrip(q)
	})
}

func fixture(t *testing.T) ([]string, string, *storageplan.Receipt) {
	t.Helper()
	return fixtureWithThreshold(t, 3)
}

func fixtureWithThreshold(t *testing.T, threshold int) ([]string, string, *storageplan.Receipt) {
	t.Helper()
	d := t.TempDir()
	source := filepath.Join(d, "private-source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(source, "confidential.txt")
	write(t, f, []byte("private-content"))
	old := time.Now().Add(-365 * 24 * time.Hour)
	if err := os.Chtimes(f, old, old); err != nil {
		t.Fatal(err)
	}
	inv, err := storageplan.Analyze(t.Context(), []string{source}, 90)
	if err != nil {
		t.Fatal(err)
	}
	parts := []string{filepath.Join(d, "one"), filepath.Join(d, "two"), filepath.Join(d, "three")}
	if _, err = storageplan.PrepareOutputsWithThreshold(t.Context(), inv, parts, threshold); err != nil {
		t.Fatal(err)
	}
	receipt, err := storageplan.Archive(t.Context(), inv, parts, []byte(password))
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(d, "webdav.json")
	write(t, config, []byte(configJSON))
	slices.Reverse(parts) // part header number, never user argument order
	return parts, config, receipt
}

func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func envValue(key string) string { return "Bearer test-" + key }

func TestPublishRequiresApprovalAndVerifiedArchive(t *testing.T) {
	parts, config, receipt := fixture(t)
	offline := route(func(_ *http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, errRemote })
	denied := func(string) string { t.Fatal("unexpected credential lookup"); return "" }
	call := func(approval string, pass string) (*Report, error) {
		return run(t.Context(), parts, config, []byte(pass), approval, offline, denied)
	}
	preview, err := call("", password)
	if err != nil || preview.Status != "preview" || len(preview.Approval) != 64 || preview.Parts[0].SHA256 != receipt.Parts[0].SHA256 {
		t.Fatal(preview, err)
	}
	approval := preview.Approval
	if _, err = call(strings.Repeat("0", 64), password); err == nil {
		t.Fatal("wrong approval accepted")
	}
	if _, err = call(approval, "a different password"); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, err = run(t.Context(), parts, config, []byte(password), approval, offline, func(string) string { return "Bearer duplicate" }); err == nil {
		t.Fatal("identical credentials accepted")
	}
	write(t, config, []byte(strings.Replace(configJSON, "private-folder", "CHANGED", 1)))
	if _, err = call(approval, password); err == nil {
		t.Fatal("config change accepted")
	}
	write(t, config, []byte(configJSON))
	write(t, receipt.Parts[1].Path, []byte("forgery"))
	if _, err = call(approval, password); !errors.Is(err, errArchive) {
		t.Fatal("tamper accepted", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = run(ctx, parts, config, []byte(password), approval, offline, denied); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPublishPartialReadbackRetryAndConflict(t *testing.T) {
	parts, config, receipt := fixture(t)
	preview, err := Run(t.Context(), parts, config, []byte(password), "")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	stored := map[string][]byte{}
	var puts []string
	targets, err := parseTargets([]byte(configJSON))
	if err != nil {
		t.Fatal(err)
	}
	corrupt := true
	remote := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		i := slices.IndexFunc(targets, func(x target) bool { return r.Host == x.Host })
		if i < 0 || "https://"+r.Host+r.URL.Path != targets[i].URL+preview.Parts[i].Name ||
			r.Header.Get("Authorization") != envValue(targets[i].AuthEnv) || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("unexpected destination or authorization")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.Method {
		case "GET":
			b, ok := stored[r.Host]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if i == 1 && corrupt {
				b = bytes.Repeat([]byte("!"), len(b))
			}
			_, _ = w.Write(b)
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" || stored[r.Host] != nil {
				t.Error("overwrite")
				w.WriteHeader(412)
				return
			}
			b, e := io.ReadAll(r.Body)
			if e != nil || r.ContentLength != receipt.Parts[i].Bytes || fmt.Sprintf("%x", sha256.Sum256(b)) != receipt.Parts[i].SHA256 || bytes.Contains(b, []byte("private-content")) {
				t.Error("wrong encrypted object")
			}
			stored[r.Host] = b
			puts = append(puts, r.Host)
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	})
	call := func() (*Report, error) {
		return run(t.Context(), parts, config, []byte(password), preview.Approval, remote, envValue)
	}
	report, err := call()
	if !errors.Is(err, errConflict) || report.Status != "incomplete" || report.Parts[0].Status != "verified" ||
		report.Parts[1].Status != "unverified" || report.Parts[2].Status != "planned" {
		t.Fatal(report, err)
	}
	mu.Lock()
	corrupt = false
	mu.Unlock()
	report, err = call()
	if err != nil || report.Status != "verified" || report.Parts[0].Status != "already_verified" ||
		report.Parts[1].Status != "already_verified" || report.Parts[2].Status != "verified" {
		t.Fatal(report, err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{password, "confidential", "private-folder", "DR_DAV_", "Bearer", filepath.Dir(config)} {
		if bytes.Contains(data, []byte(s)) {
			t.Error("report leaked sensitive data")
		}
	}
	mu.Lock()
	stored["one.example"] = []byte("remote pre-existing content")
	mu.Unlock()
	report, err = call()
	if !errors.Is(err, errConflict) || report.Parts[0].Status != "blocked" {
		t.Fatal(report, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(puts, []string{"one.example", "two.example", "three.example"}) {
		t.Fatal(puts)
	}
	for _, p := range receipt.Parts {
		if _, e := os.Stat(p.Path); e != nil {
			t.Error(e)
		}
	}
}

func TestPublishRedirectsAndCreatePreconditions(t *testing.T) {
	_, _, receipt := fixture(t)
	for _, status := range []int{301, 307, 412, 204, 200} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			rt := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Host != "one.example" || r.URL.Path != "/obj" {
					t.Error("redirect followed")
				}
				if r.Method == "GET" && status != 301 {
					w.WriteHeader(404)
					return
				}
				if status == 301 || status == 307 {
					w.Header().Set("Location", "https://other.example/secret")
				}
				w.WriteHeader(status)
			})
			client := webdavClient(rt)
			_, err := upload(t.Context(), client, receipt.Parts[0], "https://one.example/obj", authorization{endpoint: "https://one.example/obj", webdav: "Bearer synthetic"})
			if err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "one.example") {
				t.Fatal(err)
			}
		})
	}
}

func TestPublishChecksBufferedBlocksBeforeSend(t *testing.T) {
	file := filepath.Join(t.TempDir(), "archive.dr3")
	body := bytes.Repeat([]byte{7}, (4<<20)+100)
	write(t, file, body)
	p := storageplan.Part{Path: file, Bytes: int64(len(body)), SHA256: fmt.Sprintf("%x", sha256.Sum256(body))}
	r, err := openChecked(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer r.file.Close()
	body[len(body)-1] = 8
	write(t, file, body)
	if n, e := io.Copy(io.Discard, r); !errors.Is(e, errArchive) || n != 4<<20 {
		t.Fatal(n, e)
	}
	if _, err = openChecked(t.Context(), p); !errors.Is(err, errArchive) {
		t.Fatal("replaced file accepted")
	}
}

func TestPublishValidation(t *testing.T) {
	for _, s := range []string{"http://one.example/", "https://two.example/", "https://user@one.example/", "https://localhost/", "https://host.local/", "https://127.0.0.1/", "https://one.example:443/", "https://one.example/?key=1", "https://one.example/#", "https://one.example/../", "https://one.example/%2e/", "https://one.example/abc"} {
		if _, err := parseTargets([]byte(strings.Replace(configJSON, "https://one.example/private-folder/", s, 1))); err == nil {
			t.Fatal("unsafe destination accepted")
		}
	}
	for _, s := range []string{
		strings.Replace(configJSON, "DR_DAV_ONE", "DR_DAV_TWO", 1),
		strings.Replace(configJSON, "DR_DAV_ONE", "PATH", 1),
		strings.Replace(configJSON, "true", "false", 1),
		strings.Replace(configJSON, `"createOnly":true`, `"createOnly":false,"createOnly":true`, 1),
		strings.Replace(configJSON, `"url"`, `"password":"redacted","url"`, 1),
		configJSON + "{}",
	} {
		if _, err := parseTargets([]byte(s)); err == nil {
			t.Fatal("unsafe fields accepted")
		}
	}
	if !validAuth("Basic dXNlcjpwYXNz") || !validAuth("Bearer a.b-c_123") {
		t.Error("valid auth rejected")
	}
	for _, s := range []string{"", "Basic invalid", "Bearer a\r\nExtra: b", "Bearer ", "Digest test", "Basic dXNlcg=="} {
		if validAuth(s) {
			t.Error("unsafe auth accepted")
		}
	}
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "100.64.0.1", "169.254.169.254", "::1", "::ffff:127.0.0.1", "2001:db8::1", "fc00::1", "fe80::1", "64:ff9b::1"} {
		if publicAddress(netip.MustParseAddr(s)) {
			t.Error("unsafe address accepted", s)
		}
	}
	if !publicAddress(netip.MustParseAddr("8.8.8.8")) || !publicAddress(netip.MustParseAddr("2606:4700:4700::1111")) {
		t.Error("public address denied")
	}
	tr := transport()
	if tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify || tr.DialContext == nil {
		t.Error("unexpected transport")
	}
}

func TestPublishCancelOnFinalReadback(t *testing.T) {
	parts, config, receipt := fixture(t)
	preview, err := Run(t.Context(), parts, config, []byte(password), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	index := 0
	rt := route(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || index >= len(receipt.Parts) {
			t.Fatal("unexpected remote operation")
		}
		p := receipt.Parts[index]
		index++
		f, err := os.Open(p.Path)
		if err != nil {
			t.Fatal(err)
		}
		resp := &http.Response{StatusCode: http.StatusOK, Body: f, ContentLength: p.Bytes}
		if index == len(receipt.Parts) {
			resp.Body = cancelOnClose{f, cancel}
		}
		return resp, nil
	})
	got, err := run(ctx, parts, config, []byte(password), preview.Approval, rt, envValue)
	if !errors.Is(err, context.Canceled) || got == nil || got.Status != "incomplete" ||
		got.Parts[1].Status != "already_verified" || got.Parts[2].Status != "unverified" {
		t.Fatal(got, err)
	}
}

func TestPublishCancelDuringPutKeepsPartialReport(t *testing.T) {
	parts, config, receipt := fixture(t)
	preview, err := Run(t.Context(), parts, config, []byte(password), "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(receipt.Parts[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	remote := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Host == "one.example" && r.Method == http.MethodGet:
			_, _ = w.Write(first)
		case r.Host == "two.example" && r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case r.Host == "two.example" && r.Method == http.MethodPut:
			if n, e := io.Copy(io.Discard, r.Body); e != nil || n != receipt.Parts[1].Bytes {
				t.Error("unexpected part body")
			}
			cancel() // the service has received the bytes, verification is pending
			w.WriteHeader(http.StatusCreated)
		default:
			t.Error("unexpected destination or method")
			w.WriteHeader(http.StatusForbidden)
		}
	})
	result, err := run(ctx, parts, config, []byte(password), preview.Approval, remote, envValue)
	if !errors.Is(err, context.Canceled) || result == nil || result.Status != "incomplete" || result.Approval != preview.Approval ||
		result.Parts[0].Status != "already_verified" || result.Parts[1].Status != "unverified" || result.Parts[2].Status != "planned" {
		t.Fatal(result, err)
	}
}
