package updater

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func encodeRelease(t *testing.T, m Manifest, key ed25519.PrivateKey) ([]byte, string) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw, base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))
}

func TestOrderSignedVersions(t *testing.T) {
	order := []string{"v0.0.0", "v1.0.0-canary.3", "v1.0.0-beta.2", "v1.0.0-beta.10", "v1.0.0-rc.1", "v1.0.0", "v1.0.1", "v1.10.0", "v2.0.0"}
	for i, a := range order {
		for j, b := range order {
			c, err := CompareRelease(a, b)
			if err != nil || (i < j) != (c < 0) || (i == j) != (c == 0) {
				t.Fatalf("%s vs %s got %d, %v", a, b, c, err)
			}
		}
	}
	for _, invalid := range []string{"dev", "1.2.3", "v01.2.3", "v1.0.0-beta.00", "v2.0.0+custom", "v1.2.3\n"} {
		if _, err := CompareRelease(invalid, "v1.0.0"); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
}

func TestSignedManifestAndStrictDecoder(t *testing.T) {
	l := newClientLab(t, false)
	raw, signature := encodeRelease(t, l.source, l.release)
	if _, err := signedRelease(raw, signature, false, false, l.now); err != nil {
		t.Fatal(err)
	}
	if _, err := signedRelease(append(bytes.Clone(raw), ' '), signature, false, false, l.now); err == nil {
		t.Fatal("accepted unsigned changes")
	}
	if _, err := signedRelease(raw, signature, false, false, l.source.ExpiresAt); err == nil {
		t.Fatal("expired release accepted")
	}
	if _, err := signedRelease(raw, signature, false, true, l.source.ExpiresAt); err != nil {
		t.Fatal("historical validation", err)
	}
	for _, extra := range []string{`,"Sequence":42}`, `,"sequence":42}`, `,"other":true}`, `}{}`} {
		if _, err := ParseManifest(append(bytes.Clone(raw[:len(raw)-1]), extra...)); err == nil {
			t.Fatal("ambiguous manifest accepted", extra)
		}
	}
	if _, err := ParseManifest(bytes.Repeat([]byte(" "), manifestLimit+1)); err == nil {
		t.Fatal("oversized manifest accepted")
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Channel = "preview" },
		func(m *Manifest) { m.Version = "v1.0.0-rc.1" },
		func(m *Manifest) { m.Sequence = 0 },
		func(m *Manifest) { m.Rollout = 101 },
		func(m *Manifest) { m.PublishedAt = l.now.Add(6 * time.Minute) },
		func(m *Manifest) { m.ExpiresAt = l.now.Add(367 * 24 * time.Hour) },
		func(m *Manifest) { m.MinimumVersion = "v20.0.0" },
		func(m *Manifest) { m.Allow = []string{"serial"} },
		func(m *Manifest) { m.Assets = append(m.Assets, m.Assets[0]) },
		func(m *Manifest) { m.Assets[0].Name = "../payload" },
		func(m *Manifest) { m.Assets[0].SHA256 = strings.Repeat("g", 64) },
		func(m *Manifest) { m.Assets[0].URL = "http://example.invalid/app" },
		func(m *Manifest) { m.Assets[0].URL = "https://example.invalid/app?token=private" },
		func(m *Manifest) { m.Assets[0].Delta = &Delta{URL: m.Assets[0].URL} },
	} {
		m, err := ParseManifest(raw)
		if err != nil {
			t.Fatal(err)
		}
		change(&m)
		b, sig := encodeRelease(t, m, l.release)
		if _, err = signedRelease(b, sig, false, false, l.now); err == nil {
			t.Fatalf("invalid signed release accepted %s", b)
		}
	}
}

func TestControllerCannotSubstituteRelease(t *testing.T) {
	l := newClientLab(t, true)
	m := l.envelope()
	raw, sig := encodeRelease(t, m, l.controller)
	if _, err := signedRelease(raw, sig, true, false, l.now); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Manifest){
		func(m *Manifest) { m.Release = "" }, func(m *Manifest) { m.ReleaseSignature = sig },
		func(m *Manifest) { m.Channel = "beta" }, func(m *Manifest) { m.Version = "v3.0.0" },
		func(m *Manifest) { m.ExpiresAt = l.now.Add(25 * time.Hour) },
		func(m *Manifest) { m.Assets[0].SHA256 = strings.Repeat("a", 64) },
		func(m *Manifest) { m.Assets[0].URL = "https://example.invalid/replaced" },
	} {
		altered, err := ParseManifest(raw)
		if err != nil {
			t.Fatal(err)
		}
		change(&altered)
		body, signature := encodeRelease(t, altered, l.controller)
		if _, err = signedRelease(body, signature, true, false, l.now); err == nil {
			t.Fatal("online signature bypassed release binding")
		}
	}
	ControlPublicKey = EmbeddedPublicKey
	if _, err := signedRelease(raw, sig, true, false, l.now); err == nil {
		t.Fatal("accepted equal signing pins")
	}
}
