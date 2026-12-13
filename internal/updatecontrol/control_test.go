package updatecontrol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"data-recovery/internal/updater"
)

type lab struct {
	*Store
	dir             string
	clock           time.Time
	offline, online ed25519.PrivateKey
	handler         http.Handler
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) *lab {
	t.Helper()
	a, k, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	b, o, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	dir := filepath.Join(t.TempDir(), "state")
	check(t, Init(t.Context(), dir, a, b))
	s, err := Open(t.Context(), dir)
	check(t, err)
	t.Cleanup(func() { _ = s.Close() })
	l := &lab{s, dir, time.Now().UTC().Truncate(time.Second), k, o, nil}
	s.now = func() time.Time { return l.clock }
	l.handler, err = s.Handler(o)
	check(t, err)
	return l
}

func (l *lab) source(t *testing.T, ch, version string, seq int64, products ...string) ([]byte, []byte) {
	t.Helper()
	m := updater.Manifest{Schema: 1, Channel: ch, Sequence: seq, Version: version, Rollout: 100, PublishedAt: l.clock, ExpiresAt: l.clock.Add(72 * time.Hour)}
	for _, product := range products {
		m.Assets = append(m.Assets, updater.ReleaseAsset{Product: product, OS: runtime.GOOS, Arch: runtime.GOARCH, URL: "https://example.invalid/asset", Name: product + ".zip", SHA256: strings.Repeat("a", 64), SizeBytes: 18})
	}
	raw, err := json.Marshal(m)
	check(t, err)
	return raw, ed25519.Sign(l.offline, raw)
}

func request(handler http.Handler, method, path string, b []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func (l *lab) lease(t *testing.T, ch string) (updater.Manifest, string) {
	t.Helper()
	w := request(l.handler, "GET", "/v1/manifest/"+ch, nil)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	sign, err := base64.StdEncoding.DecodeString(w.Header().Get("X-Update-Signature"))
	check(t, err)
	if !ed25519.Verify(l.online.Public().(ed25519.PublicKey), w.Body.Bytes(), sign) {
		t.Fatal("bad envelope")
	}
	m, err := updater.ParseManifest(w.Body.Bytes())
	check(t, err)
	check(t, updater.ValidateManifest(m, l.clock))
	rawSig, err := base64.StdEncoding.DecodeString(m.ReleaseSignature)
	check(t, err)
	src, err := verifyRelease(l.offline.Public().(ed25519.PublicKey), []byte(m.Release), rawSig, l.clock)
	check(t, err)
	if src.Version != m.Version || m.ExpiresAt.Sub(m.PublishedAt) > 24*time.Hour || m.ExpiresAt.After(src.ExpiresAt) {
		t.Fatal("mismatched lease")
	}
	return m, w.Header().Get("X-Update-Ticket")
}

func (l *lab) event(t *testing.T, product, status string) event {
	t.Helper()
	m, ticket := l.lease(t, "stable")
	var id [16]byte
	_, err := rand.Read(id[:])
	check(t, err)
	return event{fmt.Sprintf("%x", id), m.Channel, m.Version, m.Sequence, status, product, ticket}
}

func post(t *testing.T, h http.Handler, e event, want int) {
	t.Helper()
	b, err := json.Marshal(e)
	check(t, err)
	if got := request(h, "POST", "/v1/events", b).Code; got != want {
		t.Fatalf("POST %s expected %d got %d", e.Status, want, got)
	}
}

func TestSignedLeaseAndGates(t *testing.T) {
	l := setup(t)
	if _, err := l.Handler(l.offline); err == nil {
		t.Fatal("offline key allowed online")
	}
	for _, ch := range []string{"stable", "beta", "canary"} {
		raw, sig := l.source(t, ch, "v1.0.0", 1, "desktop")
		if err := l.Publish(t.Context(), ch, append(raw, ' '), sig, 5, DefaultPolicy()); err == nil {
			t.Fatal("tampered release accepted")
		}
		check(t, l.Publish(t.Context(), ch, raw, sig, 5, DefaultPolicy()))
		if err := l.Publish(t.Context(), ch, raw, sig, 5, DefaultPolicy()); err == nil {
			t.Fatal("replay")
		}
		m, ticket := l.lease(t, ch)
		if m.Channel != ch || m.Rollout != 5 || ticket == "" || m.Release != string(raw) {
			t.Fatal("invalid release")
		}
	}
	check(t, l.Change(t.Context(), "stable", "pause", 1, 0))
	if err := l.Change(t.Context(), "stable", "resume", 1, 0); err == nil {
		t.Fatal("stale mutation")
	}
	m, ticket := l.lease(t, "stable")
	if !m.Paused || ticket != "" {
		t.Fatal("paused release still gets tickets")
	}
	check(t, l.Change(t.Context(), "stable", "resume", 2, 0))
	check(t, l.Change(t.Context(), "stable", "withdraw", 3, 0))
	if err := l.Change(t.Context(), "stable", "resume", 4, 0); err == nil {
		t.Fatal("revoked version resumed")
	}
	if m, _ := l.lease(t, "beta"); m.Sequence != 1 || m.Paused {
		t.Fatal("cross-channel mutation")
	}
	l.clock = l.clock.Add(73 * time.Hour)
	if got := request(l.handler, "GET", "/v1/manifest/stable", nil).Code; got != 503 {
		t.Fatalf("expired release %d", got)
	}
}

func TestStagePromotionAndCriticalRollback(t *testing.T) {
	l := setup(t)
	ctx := t.Context()
	p := Policy{Step: 25, MinReports: 20, ObserveMinutes: 10, PromoteBelow: 3, StopAt: 10, Critical: 3, AutoRollback: true}
	raw, sig := l.source(t, "stable", "v1.0.0", 1, "desktop", "cli")
	check(t, l.Publish(ctx, "stable", raw, sig, 100, p))
	check(t, l.Change(ctx, "stable", "mark-good", 1, 0))
	raw, sig = l.source(t, "stable", "v1.0.1", 2, "desktop", "cli")
	check(t, l.Publish(ctx, "stable", raw, sig, 2, p))
	for range 20 {
		post(t, l.handler, l.event(t, "desktop", "installed"), 204)
	}
	l.clock = l.clock.Add(11 * time.Minute)
	check(t, l.Tick(ctx))
	stat, err := l.Status(ctx, "stable")
	check(t, err)
	if stat.Sequence != 3 || stat.Rollout != 2 {
		t.Fatal("partial sample promoted")
	}
	late := l.event(t, "cli", "failed")
	for range 20 {
		post(t, l.handler, l.event(t, "cli", "installed"), 204)
	}
	post(t, l.handler, late, 204)
	stat, err = l.Status(ctx, "stable")
	check(t, err)
	if stat.Sequence != 4 || stat.Rollout != 27 || stat.Total.Reports != 0 || stat.History[0].Total.Reports != 41 || stat.History[0].Total.Failed != 1 {
		t.Fatal(stat)
	}
	for range 3 {
		post(t, l.handler, l.event(t, "cli", "crashed"), 204)
	}
	m, _ := l.lease(t, "stable")
	if m.Paused || m.Sequence != 5 || m.Version != "v1.0.0" || !slices.Contains(m.Revoked, "v1.0.1") {
		t.Fatal("rollback policy", m.Version)
	}
	if err = l.Publish(ctx, "stable", raw, sig, 3, p); err == nil {
		t.Fatal("revoked version reissued")
	}
}

func TestAnonymousConcurrentRetriesAndStrictInput(t *testing.T) {
	l := setup(t)
	ctx := t.Context()
	raw, sig := l.source(t, "stable", "v2.0.0", 1, "desktop")
	check(t, l.Publish(ctx, "stable", raw, sig, 5, DefaultPolicy()))
	other, err := Open(ctx, l.dir)
	check(t, err)
	defer other.Close()
	h, err := other.Handler(l.online)
	check(t, err)
	e := l.event(t, "desktop", "installed")
	b, err := json.Marshal(e)
	check(t, err)
	for _, extra := range []string{`,"id":"00000000000000000000000000000000"}`, `,"path":"/private"}`, `}{}`} {
		if got := request(h, "POST", "/v1/events", append(bytes.Clone(b[:len(b)-1]), extra...)).Code; got != 400 {
			t.Fatal("extra data accepted", got)
		}
	}
	forged := e
	forged.Sequence++
	post(t, h, forged, 403)
	forged = e
	forged.Product = "cli"
	post(t, h, forged, 400)
	var wg sync.WaitGroup
	for i := range 16 {
		handler := []http.Handler{h, l.handler}[i%2]
		wg.Go(func() {
			if got := request(handler, "POST", "/v1/events", b).Code; got != 204 {
				t.Errorf("concurrent report %d", got)
			}
		})
	}
	wg.Wait()
	retry := l.event(t, "desktop", "crashed")
	retry.ID = e.ID
	post(t, h, retry, 204)
	retry.ID = strings.Repeat("c", 32)
	retry.Ticket = e.Ticket
	post(t, h, retry, 204)
	state, err := l.Status(ctx, "stable")
	check(t, err)
	if state.Total.Reports != 1 || state.Total.Installed != 1 {
		t.Fatal(state.Total)
	}
	db, err := os.ReadFile(filepath.Join(l.dir, databaseFile))
	check(t, err)
	for _, private := range []string{e.ID, e.Ticket, "192.0.2.1", string(l.online.Seed())} {
		if bytes.Contains(db, []byte(private)) {
			t.Fatal("sensitive data persisted")
		}
	}
	l.clock = l.clock.Add(25 * time.Hour)
	post(t, l.handler, e, 410)
	check(t, l.Tick(ctx))
	check(t, l.transaction(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow("SELECT COUNT(*) FROM used").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			return fmt.Errorf("retained %d expired hashes", n)
		}
		return nil
	}))
}

func TestRealUpdateClient(t *testing.T) {
	l := setup(t)
	ctx := t.Context()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, t.TempDir())
	}
	url, online, offline, current, channel := updater.ControlURL, updater.ControlPublicKey, updater.EmbeddedPublicKey, updater.Version, updater.DefaultChannel
	t.Cleanup(func() {
		updater.ControlURL, updater.ControlPublicKey, updater.EmbeddedPublicKey, updater.Version, updater.DefaultChannel = url, online, offline, current, channel
	})
	server := httptest.NewServer(l.handler)
	defer server.Close()
	updater.ControlURL = server.URL
	updater.ControlPublicKey = base64.StdEncoding.EncodeToString(l.online.Public().(ed25519.PublicKey))
	updater.EmbeddedPublicKey = base64.StdEncoding.EncodeToString(l.offline.Public().(ed25519.PublicKey))
	updater.Version = "v1.0.0"
	updater.DefaultChannel = "stable"
	raw, sig := l.source(t, "stable", "v1.0.1", 1, "cli")
	check(t, l.Publish(ctx, "stable", raw, sig, 100, DefaultPolicy()))
	client := updater.Client{Product: "cli"}
	for range 2 {
		r, err := client.Check(ctx)
		check(t, err)
		if !r.HasUpdate || r.LatestVersion != "v1.0.1" || r.Sequence != 1 {
			t.Fatal(r)
		}
		l.clock = l.clock.Add(time.Second)
	}
	check(t, l.Change(ctx, "stable", "pause", 1, 0))
	r, err := client.Check(ctx)
	check(t, err)
	if r.HasUpdate || r.Reason != "paused" {
		t.Fatal("pause bypassed", r)
	}
}

func TestWithdrawalAndTimerOnlyPromotion(t *testing.T) {
	l := setup(t)
	ctx := t.Context()
	p := Policy{Step: 25, MinReports: 20, ObserveMinutes: 10, PromoteBelow: 3, StopAt: 10, Critical: 3, AutoRollback: true}
	raw, sig := l.source(t, "stable", "v2.0.0", 4, "desktop")
	check(t, l.Publish(ctx, "stable", raw, sig, 86, p))
	for range 20 {
		post(t, l.handler, l.event(t, "desktop", "installed"), 204)
	}
	state, err := l.Status(ctx, "stable")
	check(t, err)
	if state.Sequence != 4 {
		t.Fatal("premature promotion")
	}
	l.clock = l.clock.Add(11 * time.Minute)
	check(t, l.Tick(ctx))
	state, err = l.Status(ctx, "stable")
	check(t, err)
	if state.Rollout != 100 || state.Sequence != 5 {
		t.Fatal("timer failed", state)
	}
	for range 18 {
		post(t, l.handler, l.event(t, "desktop", "installed"), 204)
	}
	for range 2 {
		post(t, l.handler, l.event(t, "desktop", "download_failed"), 204)
	}
	state, err = l.Status(ctx, "stable")
	check(t, err)
	if state.Sequence != 6 || !state.Paused || state.Action != "auto-withdraw" || state.History[0].Total.FailurePercent != 10 || state.RollbackReady {
		t.Fatal("missing known-good should withdraw", state)
	}
}

func TestTargetRulesAreAtomic(t *testing.T) {
	l := setup(t)
	raw, sig := l.source(t, "stable", "v2.0.0", 4, "desktop")
	check(t, l.Publish(t.Context(), "stable", raw, sig, 1, DefaultPolicy()))
	id := strings.Repeat("a", 64)
	rules := fmt.Sprintf(`{"minimumVersion":"v1.1.0","allow":["%s"],"deny":[]}`, id)
	check(t, l.Target(t.Context(), "stable", 4, []byte(rules)))
	for _, bad := range []string{
		strings.Replace(rules, "v1.1.0", "v3.0.0", 1), strings.Replace(rules, id, "private", 1),
		strings.Replace(rules, "[]", `["`+id+`"]`, 1), strings.Replace(rules, "[]", "null", 1),
		`{"allow":[],"deny":[]}`, `{"allow":[],"allow":[],"deny":[],"minimumVersion":""}`,
	} {
		if err := l.Target(t.Context(), "stable", 5, []byte(bad)); err == nil {
			t.Fatal("accepted bad target policy")
		}
	}
	m, _ := l.lease(t, "stable")
	if m.Sequence != 5 || m.MinimumVersion != "v1.1.0" || !slices.Equal(m.Allow, []string{id}) {
		t.Fatal("bad policy not rolled back")
	}
	st, err := l.Status(t.Context(), "stable")
	check(t, err)
	b, err := json.Marshal(st)
	check(t, err)
	if st.AllowCount != 1 || bytes.Contains(b, []byte(id)) {
		t.Fatal("status leaked cohort identifiers")
	}
}

func TestReadOnlyFeedAndRateLimit(t *testing.T) {
	l := setup(t)
	if got := request(l.handler, "POST", "/v1/publish", nil).Code; got != 404 {
		t.Fatal(got)
	}
	if got := request(l.handler, "POST", "/v1/events", make([]byte, 2049)).Code; got != 413 {
		t.Fatal(got)
	}
	for range 118 {
		if got := request(l.handler, "GET", "/unknown", nil).Code; got != 404 {
			t.Fatal(got)
		}
	}
	if got := request(l.handler, "GET", "/unknown", nil).Code; got != 429 {
		t.Fatal(got)
	}
	l.clock = l.clock.Add(time.Minute)
	if got := request(l.handler, "GET", "/unknown", nil).Code; got != 404 {
		t.Fatal(got)
	}
}

func TestPrivateKeySources(t *testing.T) {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	check(t, err)
	t.Setenv("DR_CONTROL_KEY", base64.StdEncoding.EncodeToString(k.Seed()))
	loaded, err := LoadKey("")
	check(t, err)
	if !bytes.Equal(loaded, k) {
		t.Fatal("incorrect seed handling")
	}
	if _, err = LoadKey("secret"); err == nil {
		t.Fatal("ambiguous key sources")
	}
	if runtime.GOOS == "windows" {
		return
	}
	check(t, os.Unsetenv("DR_CONTROL_KEY"))
	root := t.TempDir()
	check(t, os.Chmod(root, 0700))
	path := filepath.Join(root, "control.key")
	pub, err := GenerateKey(path)
	check(t, err)
	fromFile, err := LoadKey(path)
	check(t, err)
	if !bytes.Equal(pub, fromFile.Public().(ed25519.PublicKey)) {
		t.Fatal("incorrect public key")
	}
	if _, err = GenerateKey(path); err == nil {
		t.Fatal("overwrote key")
	}
	check(t, os.Symlink(path, path+".link"))
	if _, err = LoadKey(path + ".link"); err == nil {
		t.Fatal("accepted link")
	}
	check(t, os.Chmod(path, 0644))
	if _, err = LoadKey(path); err == nil {
		t.Fatal("accepted world-readable key")
	}
}
