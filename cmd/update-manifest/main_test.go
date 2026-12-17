package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/updater"
)

const testRepo = "example/data-recovery"

func signingKeys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string, string) {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(nil)
	if e != nil {
		t.Fatal(e)
	}
	p, e := x509.MarshalPKIXPublicKey(pub)
	if e != nil {
		t.Fatal(e)
	}
	k, e := x509.MarshalPKCS8PrivateKey(priv)
	if e != nil {
		t.Fatal(e)
	}
	return pub, priv, base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: p})), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: k}))
}

func TestReleasePins(t *testing.T) {
	pub, priv, pin, text := signingKeys(t)
	_, _, online, other := signingKeys(t)
	if got, err := releasePrivate(text, pub); err != nil || !got.Equal(priv) {
		t.Fatal(err)
	}
	for _, v := range []string{"", other, text + other, "not a private key"} {
		if _, err := releasePrivate(v, pub); err == nil {
			t.Fatal("accepted wrong signing key")
		}
	}
	for tag, want := range map[string]string{"v1.2.3": "stable", "v2.3.4-beta.1": "beta", "v1.4.0-rc.2": "beta", "v1.5.0-canary.0": "canary"} {
		ch, key, err := releaseConfig(testRepo, tag, pin, "https://control.example/updates", online)
		if err != nil || ch != want || !key.Equal(pub) {
			t.Fatal(tag, err)
		}
	}
	for _, tag := range []string{"v1", "v1.0.0-rc", "v1.0.0+extra", "v1.2.4-alpha.1", "v1.2.3-beta.03", "v1.2.3\n"} {
		if _, err := releaseChannel(tag); err == nil {
			t.Fatalf("invalid tag %q", tag)
		}
	}
	for _, pair := range [][2]string{{"https://control.example", ""}, {"", online}, {"https://control.example", pin}, {"http://control.example", online}, {"https://user@control.example", online}, {"https://control.example -X other", online}} {
		if _, _, err := releaseConfig(testRepo, "v2.1.0", pin, pair[0], pair[1]); err == nil {
			t.Fatal("accepted invalid control policy")
		}
	}
	if _, _, err := releaseConfig(testRepo, "v1.2.0", "", "", ""); err == nil {
		t.Fatal("accepted absent release pin")
	}
}

func syntheticAsset(t *testing.T, a updater.ReleaseAsset, mark byte) []byte {
	t.Helper()
	b := make([]byte, 128<<10)
	b[len(b)-1] = mark
	le := binary.LittleEndian
	switch a.OS {
	case "windows":
		copy(b, "MZ")
		le.PutUint32(b[60:], 128)
		copy(b[128:], "PE\x00\x00")
		le.PutUint16(b[132:], map[string]uint16{"amd64": 0x8664, "arm64": 0xaa64}[a.Arch])
		le.PutUint16(b[150:], 2)
		le.PutUint16(b[152:], 0x20b)
		if a.Product == "desktop" {
			return b
		}
	case "darwin":
		le.PutUint32(b, 0xfeedfacf)
		le.PutUint32(b[4:], map[string]uint32{"amd64": 0x01000007, "arm64": 0x0100000c}[a.Arch])
		le.PutUint32(b[12:], 2)
	case "linux":
		copy(b, "\x7fELF\x02\x01\x01")
		le.PutUint16(b[16:], 2)
		le.PutUint16(b[18:], 62)
		if a.Product == "desktop" {
			var out bytes.Buffer
			g := gzip.NewWriter(&out)
			w := tar.NewWriter(g)
			if err := w.WriteHeader(&tar.Header{Name: "DataRecovery", Size: int64(len(b)), Mode: 0755}); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write(b); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if err := g.Close(); err != nil {
				t.Fatal(err)
			}
			return out.Bytes()
		}
	}
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	put := func(name string, data []byte) {
		f, err := w.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if a.Product == "desktop" {
		put("data-recovery.app/Contents/Info.plist", []byte("<plist><dict><key>CFBundleIdentifier</key><string>com.wails.data-recovery</string><key>CFBundleExecutable</key><string>DataRecovery</string><key>CFBundlePackageType</key><string>APPL</string></dict></plist>"))
		put("data-recovery.app/Contents/MacOS/DataRecovery", b)
	} else if a.OS == "windows" {
		put("data-recovery-cli.exe", b)
	} else {
		put("data-recovery-cli", b)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func prepareAssets(t *testing.T, key ed25519.PublicKey, version string, mark byte) options {
	t.Helper()
	opt := options{dir: t.TempDir(), version: version, repository: testRepo, channel: "stable", key: key}
	assets := assetMatrix(testRepo, version)
	if len(assets) != 10 {
		t.Fatal("incomplete matrix")
	}
	for _, a := range assets {
		for _, osName := range []string{"windows", "linux", "darwin"} {
			if strings.Contains(strings.ToLower(a.Name), osName) {
				t.Fatal("old updater would select", a.Name)
			}
		}
		if err := os.WriteFile(filepath.Join(opt.dir, a.Name), syntheticAsset(t, a, mark), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return opt
}

func releaseRead(t *testing.T, dir, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSignedRepositoryRename(t *testing.T) {
	const repo = "fwx5618177/data-recovery"
	const former = "fwx5618177/data-recovery-win"
	pub, priv, _, _ := signingKeys(t)
	for _, version := range []string{"v3.0.0", "v3.0.1", "v3.0.2", "v3.0.3"} {
		t.Run(version, func(t *testing.T) {
			old := prepareAssets(t, pub, version, 1)
			old.repository = former
			if err := old.sign(t.Context(), priv); err != nil {
				t.Fatal(err)
			}
			next := options{repository: repo, previous: old.dir, channel: "stable", key: pub, version: "v3.0.4"}
			m, err := next.verifyPrevious()
			if version == "v3.0.3" {
				if err == nil {
					t.Fatal("accepted former repository for a new release")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			fork := next
			fork.repository = testRepo
			if _, err := fork.verifyPrevious(); err == nil {
				t.Fatal("accepted migration in an unrelated repository")
			}
			// A valid signature must not allow mixing the two repositories.
			m.Assets[1].URL = assetMatrix(repo, version)[1].URL
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(old.dir, "update-stable.json")
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path+".sig", ed25519.Sign(priv, raw), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := next.verifyPrevious(); err == nil {
				t.Fatal("accepted mixed repositories")
			}
		})
	}
}

func TestReleaseCompleteMatrixAndDelta(t *testing.T) {
	key, priv, _, _ := signingKeys(t)
	first := prepareAssets(t, key, "v1.0.0", 1)
	if err := first.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	second := prepareAssets(t, key, "v1.0.1", 2)
	second.previous = first.dir
	old, err := second.verifyPrevious()
	if err != nil {
		t.Fatal(err)
	}
	second.old, second.deltas = old, true
	if err = second.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"SHA256SUMS.txt", "update-stable.json"} {
		signature := releaseRead(t, second.dir, f+".sig")
		if len(signature) != 64 || !ed25519.Verify(key, releaseRead(t, second.dir, f), signature) {
			t.Fatal("invalid raw signature", f)
		}
	}
	latest, err := updater.ParseManifest(releaseRead(t, second.dir, "update-stable.json"))
	if err != nil || latest.Sequence <= old.Sequence || len(latest.Assets) != 10 {
		t.Fatal(err)
	}
	sums := string(releaseRead(t, second.dir, "SHA256SUMS.txt"))
	patches := 0
	for i, a := range latest.Assets {
		if !strings.Contains(sums, a.SHA256+"  "+a.Name+"\n") {
			t.Fatal("missing asset checksum")
		}
		if a.Delta == nil {
			continue
		}
		patches++
		if a.Delta.BaseSHA256 != old.Assets[i].SHA256 || a.Delta.URL != a.URL+".drdelta" || !strings.Contains(sums, a.Delta.SHA256+"  "+a.Name+".drdelta\n") {
			t.Fatal("patch mismatch")
		}
	}
	if patches == 0 {
		t.Fatal("no usable patches")
	}
	second.version = first.version
	if _, err = second.verifyPrevious(); err == nil {
		t.Fatal("accepted replayed version")
	}
	second.version = "v1.0.2"
	if err = os.WriteFile(filepath.Join(first.dir, "update-stable.json.sig"), make([]byte, 64), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = second.verifyPrevious(); err == nil {
		t.Fatal("accepted bad signature")
	}
}

func TestReleaseRefusesUnexpectedInput(t *testing.T) {
	key, priv, _, _ := signingKeys(t)
	opt := prepareAssets(t, key, "v3.2.1", 1)
	for _, name := range []string{"unknown-file", assetMatrix(testRepo, opt.version)[0].Name} {
		path := filepath.Join(opt.dir, name)
		if err := os.WriteFile(path, []byte("invalid"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := opt.sign(t.Context(), priv); err == nil {
			t.Fatal("signed invalid input", name)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := opt.sign(t.Context(), priv); err == nil {
		t.Fatal("signed incomplete release")
	}
	if _, err := os.Lstat(filepath.Join(opt.dir, "update-stable.json")); !os.IsNotExist(err) {
		t.Fatal("published partial signature")
	}
}

func TestDmgIsSignedButNotAnUpdateTarget(t *testing.T) {
	key, priv, _, _ := signingKeys(t)
	opt := prepareAssets(t, key, "v3.3.1", 1)
	name := "DataRecovery-v3.3.1-mac-arm64.dmg"
	if err := os.WriteFile(filepath.Join(opt.dir, name), []byte("dmg payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := opt.sign(t.Context(), priv); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(releaseRead(t, opt.dir, "SHA256SUMS.txt")), name) ||
		strings.Contains(string(releaseRead(t, opt.dir, "update-stable.json")), name) {
		t.Fatal("incorrect DMG distribution")
	}
}
