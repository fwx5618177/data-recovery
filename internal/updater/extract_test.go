package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fixtureExecutable(platform, arch string) []byte {
	b := make([]byte, 256)
	le := binary.LittleEndian
	switch platform {
	case "linux":
		copy(b, "\x7fELF\x02\x01\x01")
		le.PutUint16(b[16:], 3)
		le.PutUint16(b[18:], map[string]uint16{"amd64": 62, "arm64": 183}[arch])
	case "windows":
		copy(b, "MZ")
		le.PutUint32(b[60:], 128)
		copy(b[128:], "PE\x00\x00")
		le.PutUint16(b[132:], map[string]uint16{"amd64": 0x8664, "arm64": 0xaa64}[arch])
		le.PutUint16(b[150:], 2)
		le.PutUint16(b[152:], 0x20b)
	case "darwin":
		le.PutUint32(b, 0xfeedfacf)
		le.PutUint32(b[4:], map[string]uint32{"amd64": 0x01000007, "arm64": 0x0100000c}[arch])
		le.PutUint32(b[12:], 2)
	}
	return b
}

type payloadZIPEntry struct {
	name string
	mode os.FileMode
	b    []byte
}

func payloadZIP(t *testing.T, items ...payloadZIPEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, item := range items {
		h := &zip.FileHeader{Name: item.name, Method: zip.Deflate}
		h.SetMode(item.mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write(item.b); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func payloadTar(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	g := gzip.NewWriter(&b)
	w := tar.NewWriter(g)
	if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0755, Size: int64(len(data)), Format: tar.FormatGNU}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

const testBundleInfo = `<?xml version="1.0"?><plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.wails.data-recovery</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleExecutable</key><string>DataRecovery</string></dict></plist>`

func payloadApp(t *testing.T, plist string) []byte {
	t.Helper()
	return payloadZIP(t,
		payloadZIPEntry{"data-recovery.app/", os.ModeDir | 0755, nil},
		payloadZIPEntry{"data-recovery.app/Contents/MacOS/DataRecovery", 0755, fixtureExecutable("darwin", "amd64")},
		payloadZIPEntry{"data-recovery.app/Contents/Info.plist", 0644, []byte(plist)},
		payloadZIPEntry{"data-recovery.app/Contents/_CodeSignature/CodeResources", 0644, []byte("test signature")},
		payloadZIPEntry{"__MACOSX/data-recovery.app/._Contents", 0644, []byte("unused Finder metadata")})
}

func verifyExtract(t *testing.T, p Pending, data, want []byte) {
	t.Helper()
	testPayloadWrite(t, p.BinaryPath, data)
	dest := t.TempDir()
	got, err := ExtractPackage(p, dest)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil || len(entries) != 1 || filepath.Join(dest, entries[0].Name()) != got {
		t.Fatal(got, entries, err)
	}
	check := got
	if p.OS == "darwin" && p.Product == "desktop" {
		if filepath.Base(got) != "data-recovery.app" {
			t.Fatal(got)
		}
		check = filepath.Join(got, "Contents", "MacOS", "DataRecovery")
	}
	if !bytes.Equal(testPayloadRead(t, check), want) {
		t.Fatal("not the approved executable")
	}
	if st, e := os.Stat(check); e != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0700 {
		t.Fatal("unexpected executable permissions", st, e)
	}
	if _, err = ExtractPackage(p, dest); err == nil {
		t.Fatal("reused a nonempty directory")
	}
}

func TestPayloadExtractPlatforms(t *testing.T) {
	for _, platform := range []string{"linux", "darwin", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(platform+"-"+arch, func(t *testing.T) {
				bin := fixtureExecutable(platform, arch)
				cli := "data-recovery-cli"
				if platform == "windows" {
					cli += ".exe"
				}
				raw := payloadZIP(t, payloadZIPEntry{cli, 0644, bin}, payloadZIPEntry{"scripts/guide.ps1", 0755, []byte("guide")}, payloadZIPEntry{".agents/skills/disk-surface/SKILL.md", 0644, []byte("skill")})
				p := testPendingPayload(t, "cli", platform, "disk-cli-v9.8.7-pc-"+arch+".zip", raw)
				p.Arch = arch
				verifyExtract(t, p, raw, bin)
			})
		}
	}
	linux, windows, mac := fixtureExecutable("linux", "amd64"), fixtureExecutable("windows", "amd64"), fixtureExecutable("darwin", "amd64")
	for _, test := range []struct {
		platform, name string
		raw, bin       []byte
	}{
		{"linux", "DataRecovery-v9.8.7-gnu-amd64.tar.gz", payloadTar(t, "DataRecovery", linux), linux},
		{"linux", "DataRecovery-v9.8.7-gnu-amd64", linux, linux},
		{"windows", "DataRecovery-v9.8.7-pc-amd64.exe", windows, windows},
		{"darwin", "DataRecovery-v9.8.7-mac-amd64.zip", payloadApp(t, testBundleInfo), mac},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := testPendingPayload(t, "desktop", test.platform, test.name, test.raw)
			verifyExtract(t, p, test.raw, test.bin)
		})
	}
}

func TestPayloadExtractDitto(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS ditto compatibility")
	}
	work := t.TempDir()
	app := filepath.Join(work, "data-recovery.app")
	dir := filepath.Join(app, "Contents", "MacOS")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	bin := fixtureExecutable("darwin", "amd64")
	testPayloadWrite(t, filepath.Join(dir, "DataRecovery"), bin)
	testPayloadWrite(t, filepath.Join(app, "Contents", "Info.plist"), []byte(testBundleInfo))
	out := filepath.Join(work, "package.zip")
	if err := exec.CommandContext(t.Context(), "/usr/bin/ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", app, out).Run(); err != nil {
		t.Fatal(err)
	}
	data := testPayloadRead(t, out)
	p := testPendingPayload(t, "desktop", "darwin", "DataRecovery-v9.8.7-mac-amd64.zip", data)
	verifyExtract(t, p, data, bin)
}

func TestPayloadExtractRejectsUnsafe(t *testing.T) {
	bin := fixtureExecutable("linux", "amd64")
	cli := payloadZIPEntry{"data-recovery-cli", 0755, bin}
	entry := func(name string, mode os.FileMode) []byte {
		return payloadZIP(t, cli, payloadZIPEntry{name, mode, []byte("unexpected")})
	}
	tgz := payloadTar(t, "DataRecovery", bin)
	for _, test := range []struct {
		why, product, platform, file string
		data                         []byte
	}{
		{"escape", "cli", "linux", "cli.zip", entry("../other", 0600)},
		{"absolute", "cli", "linux", "cli.zip", entry("/dir/out", 0600)},
		{"alternate stream", "cli", "linux", "cli.zip", entry("a:stream", 0600)},
		{"backslash", "cli", "linux", "cli.zip", entry(`..\unsafe`, 0600)},
		{"symlink", "cli", "linux", "cli.zip", entry("guide", os.ModeSymlink|0600)},
		{"duplicate", "cli", "linux", "cli.zip", entry(cli.name, 0600)},
		{"case alias", "cli", "linux", "cli.zip", entry("DATA-RECOVERY-CLI", 0600)},
		{"unexpected executable", "cli", "linux", "cli.zip", entry("dir/data-recovery-cli.exe", 0600)},
		{"bad manifest", "desktop", "darwin", "mac.zip", payloadApp(t, strings.ReplaceAll(testBundleInfo, "com.wails", "com.other"))},
		{"wrong launch", "desktop", "darwin", "mac.zip", payloadApp(t, strings.ReplaceAll(testBundleInfo, "DataRecovery", "other"))},
		{"invalid executable", "desktop", "windows", "setup.exe", bin},
		{"wrong architecture", "desktop", "linux", "unix", fixtureExecutable("linux", "arm64")},
		{"tar escape", "desktop", "linux", "linux.tar.gz", payloadTar(t, "../out", bin)},
		{"tar second member", "desktop", "linux", "linux.tar.gz", append(bytes.Clone(tgz), tgz...)},
		{"tar truncated", "desktop", "linux", "linux.tar.gz", tgz[:len(tgz)-3]},
		{"wrong hash", "desktop", "linux", "binary", bin},
		{"wrong size", "desktop", "linux", "binary", bin},
	} {
		t.Run(test.why, func(t *testing.T) {
			p := testPendingPayload(t, test.product, test.platform, test.file, test.data)
			testPayloadWrite(t, p.BinaryPath, test.data)
			switch test.why {
			case "wrong hash":
				p.SHA256 = strings.Repeat("a", 64)
			case "wrong size":
				p.SizeBytes--
			}
			dest := t.TempDir()
			if path, err := ExtractPackage(p, dest); err == nil || path != "" {
				t.Fatal("accepted", path)
			}
			if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
				t.Fatal("left partial extraction", files, err)
			}
		})
	}
}
