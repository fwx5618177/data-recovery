package updater

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Entirely synthetic transport. No network, real executable or helper launch.
type clientLab struct {
	t                   *testing.T
	client              Client
	now                 time.Time
	source              Manifest
	release, controller ed25519.PrivateKey
	payload             []byte
	ticket              string
	offline             bool
	downloads           int
	adjustPolicy        func(*Manifest)
	onReport            func([]byte) int
}

func newClientLab(t *testing.T, controlled bool) *clientLab {
	t.Helper()
	isolateConfig(t)
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "")
	channel, current, base, key, policy := DefaultChannel, Version, ControlURL, EmbeddedPublicKey, ControlPublicKey
	t.Cleanup(func() {
		DefaultChannel, Version, ControlURL, EmbeddedPublicKey, ControlPublicKey = channel, current, base, key, policy
	})
	DefaultChannel, Version, ControlURL = "stable", "v1.0.0", ""
	if controlled {
		ControlURL = "https://control.invalid"
	}
	pub, release, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	online, controller, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	EmbeddedPublicKey = base64.StdEncoding.EncodeToString(pub)
	ControlPublicKey = base64.StdEncoding.EncodeToString(online)
	l := &clientLab{t: t, release: release, controller: controller, now: time.Now().UTC().Truncate(time.Second), payload: []byte("synthetic, non-executable bytes")}
	l.ticket = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 56))
	l.client = Client{Product: "cli", Owner: "owner", Repo: "repo", transport: l}
	l.source = Manifest{Schema: 1, Version: "v2.0.0", Channel: "stable", Sequence: 5, Rollout: 100, PublishedAt: l.now.Add(-time.Minute), ExpiresAt: l.now.Add(time.Hour),
		Assets: []ReleaseAsset{{Name: "test-package.zip", Product: "cli", OS: runtime.GOOS, Arch: runtime.GOARCH, URL: "https://payload.invalid/data", SizeBytes: int64(len(l.payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256(l.payload))}}}
	return l
}

func (l *clientLab) envelope() Manifest {
	m := l.source
	raw, sig := encodeRelease(l.t, m, l.release)
	m.Release, m.ReleaseSignature = string(raw), sig
	m.PublishedAt = l.now
	m.ExpiresAt = l.now.Add(30 * time.Minute)
	if l.adjustPolicy != nil {
		l.adjustPolicy(&m)
	}
	return m
}

func (l *clientLab) RoundTrip(req *http.Request) (*http.Response, error) {
	if l.offline {
		return nil, errors.New("synthetic offline failure")
	}
	w := httptest.NewRecorder()
	addr := req.URL.String()
	raw, sig := encodeRelease(l.t, l.source, l.release)
	switch {
	case addr == "https://control.invalid/v1/events" && req.Method == "POST" && l.onReport != nil:
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
		w.WriteHeader(l.onReport(b))
	case req.Method != "GET":
		l.t.Fatalf("unexpected request %s %s", req.Method, addr)
	case addr == "https://control.invalid/v1/manifest/stable":
		body, signature := encodeRelease(l.t, l.envelope(), l.controller)
		w.Header().Set("X-Update-Signature", signature)
		w.Header().Set("X-Update-Ticket", l.ticket)
		_, _ = w.Write(body)
	case addr == "https://github.com/owner/repo/releases/download/updates-stable/update-stable.json":
		_, _ = w.Write(raw)
	case addr == "https://github.com/owner/repo/releases/download/updates-stable/update-stable.json.sig":
		b, err := base64.StdEncoding.DecodeString(sig)
		if err != nil {
			return nil, err
		}
		_, _ = w.Write(b)
	case addr == "https://payload.invalid/data":
		l.downloads++
		_, _ = w.Write(l.payload)
	default:
		l.t.Fatalf("unexpected request %s", addr)
	}
	return w.Result(), nil
}

func (l *clientLab) stage() *Pending {
	l.t.Helper()
	p, err := l.client.Stage(l.t.Context(), l.source.Version, nil)
	if err != nil {
		l.t.Fatal(err)
	}
	if p == nil || VerifyPending(*p) != nil || p.Product != "cli" || p.Version != l.source.Version || p.Channel != "stable" {
		l.t.Fatal("wrong staged package")
	}
	return p
}

func TestClientReplayAndChannels(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		t.Run(fmt.Sprintf("managed=%v", controlled), func(t *testing.T) {
			l := newClientLab(t, controlled)
			ctx := t.Context()
			r, err := l.client.Check(ctx)
			if err != nil || !r.HasUpdate || len(r.Assets) != 1 {
				t.Fatal(r, err)
			}
			l.now = l.now.Add(time.Second)
			if _, err = l.client.Check(ctx); err != nil {
				t.Fatal("renewed lease rejected", err)
			}
			l.source.Rollout = 3
			if _, err = l.client.Check(ctx); err == nil {
				t.Fatal("same-sequence policy mutation")
			}
			l.source.Sequence--
			if _, err = l.client.Check(ctx); err == nil {
				t.Fatal("replay")
			}
			l.source.Sequence += 2
			l.source.Channel = "beta"
			if _, err = l.client.Check(ctx); !errors.Is(err, ErrPolicyChanged) {
				t.Fatal("wrong channel", err)
			}
			l.source.Channel = "stable"
			if controlled {
				l.adjustPolicy = func(m *Manifest) { m.Paused = true }
			} else {
				l.source.Paused = true
			}
			if _, err = l.client.Stage(ctx, "", nil); !errors.Is(err, ErrNoUpdate) {
				t.Fatal("paused release", err)
			}
			if l.downloads != 0 {
				t.Fatal("metadata fetched an asset")
			}
		})
	}
}

func TestClientStageRejectsReplacement(t *testing.T) {
	l := newClientLab(t, true)
	ctx := t.Context()
	if _, err := l.client.Stage(ctx, "v0.1.0", nil); !errors.Is(err, ErrPolicyChanged) || l.downloads != 0 {
		t.Fatal("wrong displayed version downloaded", err)
	}
	l.payload[0] ^= 1
	if _, err := l.client.Stage(ctx, "", nil); !errors.Is(err, errPayload) {
		t.Fatal("bad download", err)
	}
	if p, err := LoadPendingFor("cli"); err != nil || p != nil {
		t.Fatal("published corrupted download", err)
	}
	l.payload[0] ^= 1
	p := l.stage()
	_ = l.stage()
	if l.downloads != 2 {
		t.Fatal("intact authenticated package not reused")
	}
	if err := os.WriteFile(p.BinaryPath, []byte(strings.Repeat("x", len(l.payload))), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := l.client.Stage(ctx, "", nil); !errors.Is(err, errPayload) {
		t.Fatal("untrusted reuse", err)
	}
	if err := l.client.Apply(ctx); !errors.Is(err, errPayload) {
		t.Fatal("tampered apply", err)
	}
}

func TestOfflineReleaseRevocationAndApply(t *testing.T) {
	l := newClientLab(t, false)
	ctx := t.Context()
	p := l.stage()
	if err := VerifyHistorical(*p); err != nil {
		t.Fatal(err)
	}
	l.offline = true
	if err := l.client.Apply(ctx); err == nil {
		t.Fatal("offline apply")
	}
	if cached, err := LoadPendingFor("cli"); err != nil || cached == nil {
		t.Fatal("network failure cleared pending", err)
	}
	l.offline = false
	l.source.Sequence++
	l.source.Paused = true
	l.source.Revoked = []string{p.Version}
	if err := l.client.Apply(ctx); !errors.Is(err, ErrPolicyChanged) {
		t.Fatal("withdrawn apply", err)
	}
	if cached, err := LoadPendingFor("cli"); err != nil || cached != nil {
		t.Fatal("withdrawn record retained", err)
	}
	if err := VerifyHistorical(*p); !errors.Is(err, ErrPolicyChanged) {
		t.Fatal("withdrawn historical target", err)
	}

	l.source.Sequence++
	l.source.Paused = false
	l.source.Revoked = nil
	if result, err := l.client.Check(ctx); err == nil && result.HasUpdate {
		t.Fatal("higher sequence resurrected revoked release")
	}
	if err := VerifyHistorical(*p); !errors.Is(err, ErrPolicyChanged) {
		t.Fatal("lost historical revocation", err)
	}
}

func TestAutomaticOptOutAndInterval(t *testing.T) {
	l := newClientLab(t, true)
	ctx := t.Context()
	l.offline = true
	if r, err := l.client.Poll(ctx, l.now); r != nil || err != nil {
		t.Fatal("CLI should default to no polling", r, err)
	}
	p := Preferences{Channel: "stable", Mode: "notify", IntervalMinutes: 15}
	if err := SetSettings("cli", p); err != nil {
		t.Fatal(err)
	}
	l.offline = false
	if r, err := l.client.Poll(ctx, l.now); err != nil || !r.HasUpdate {
		t.Fatal("no initial check", r, err)
	}
	l.offline = true
	if r, err := l.client.Poll(ctx, l.now.Add(time.Minute)); err != nil || r != nil {
		t.Fatal("checked before next interval", r, err)
	}
	if _, err := l.client.Poll(ctx, l.now.Add(15*time.Minute)); err == nil {
		t.Fatal("did not check when due")
	}
	if _, err := l.client.StageAutomatic(ctx, "", nil); !errors.Is(err, ErrNoUpdate) {
		t.Fatal("notification-only download", err)
	}
	p.Mode = "download"
	if err := SetSettings("cli", p); err != nil {
		t.Fatal(err)
	}
	l.offline = false
	if err := Decline("cli", l.source.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := l.client.StageAutomatic(ctx, "", nil); !errors.Is(err, ErrNoUpdate) {
		t.Fatal("decline ignored", err)
	}
	if r, err := l.client.Check(ctx); err != nil || !r.HasUpdate {
		t.Fatal("manual check hidden", r, err)
	}
	l.source.Sequence++
	l.source.MinimumVersion = l.source.Version
	if _, err := l.client.StageAutomatic(ctx, "", nil); err != nil {
		t.Fatal("required update blocked by dismissal", err)
	}
	if err := l.client.ApplyAutomatic(ctx, false); !errors.Is(err, ErrNoUpdate) {
		t.Fatal("auto-applied in download mode", err)
	}
	p.Mode = "idle"
	if err := SetSettings("cli", p); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "1")
	if err := l.client.ApplyAutomatic(ctx, true); !errors.Is(err, ErrNoUpdate) {
		t.Fatal("global opt-out ignored", err)
	}
	p.Channel = "beta"
	if err := SetSettings("cli", p); err != nil {
		t.Fatal(err)
	}
	if cached, err := LoadPendingFor("cli"); err != nil || cached != nil {
		t.Fatal("old channel retained", err)
	}
}

func TestDamagedCacheCanBeDownloadedAgain(t *testing.T) {
	l := newClientLab(t, false)
	p := l.stage()
	bad := bytes.Repeat([]byte{42}, len(l.payload))
	if err := os.WriteFile(p.BinaryPath, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Staged("cli"); !errors.Is(err, errPayload) {
		t.Fatal("presented tampered bytes as ready", err)
	}
	if err := l.client.Apply(t.Context()); !errors.Is(err, errPayload) {
		t.Fatal("accepted tampered bytes", err)
	}
	if _, e := os.Lstat(p.BinaryPath); !os.IsNotExist(e) {
		t.Fatal("damaged cache still blocks retry", e)
	}
	p = l.stage()
	if err := VerifyPending(*p); err != nil || l.downloads != 2 {
		t.Fatal("retry", err, l.downloads)
	}
}

func TestStaticToManagedRequiresSameOriginal(t *testing.T) {
	l := newClientLab(t, false)
	if _, e := l.client.Check(t.Context()); e != nil {
		t.Fatal(e)
	}
	ControlURL = "https://control.invalid"
	l.source.Notes = "substitute"
	if _, e := l.client.Check(t.Context()); e == nil {
		t.Fatal("allowed conflicting original for first lease")
	}
	l.source.Notes = ""
	if _, e := l.client.Check(t.Context()); e != nil {
		t.Fatal("first managed lease", e)
	}
	l.adjustPolicy = func(m *Manifest) { m.Rollout = 1 }
	if _, e := l.client.Check(t.Context()); e == nil {
		t.Fatal("repeated same-sequence transition")
	}
}
