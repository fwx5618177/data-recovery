package forensics

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func isolatedKeys(t *testing.T) {
	t.Helper()
	t.Setenv("DATA_RECOVERY_TSA_URL", "")
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, t.TempDir())
	}
}

func TestRecoveryEvidencePerTaskAndReuse(t *testing.T) {
	isolatedKeys(t)
	root := t.TempDir()
	input := filepath.Join(root, "recovered.bin")
	if err := os.WriteFile(input, []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	prev := filepath.Join(root, "evidence.zip")
	if err := os.WriteFile(prev, []byte("old archive"), 0600); err != nil {
		t.Fatal(err)
	}
	expected := []CustodyFile{{Path: input, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("content")))}}
	first, err := WriteRecoveryEvidence(root, Custody{}, expected)
	if err != nil {
		t.Fatal(err)
	}
	second, err := WriteRecoveryEvidence(root, Custody{}, expected)
	if err != nil || first == second {
		t.Fatalf("first %q second %q error %v", first, second, err)
	}
	if data, err := os.ReadFile(prev); err != nil || string(data) != "old archive" {
		t.Fatal("previous evidence overwritten")
	}
	for _, dir := range []string{first, second} {
		for _, name := range []string{"custody.json", "custody.signed.json", "custody.plist", "evidence.zip", "evidence_report.html"} {
			if fi, err := os.Stat(filepath.Join(dir, name)); err != nil || fi.Size() == 0 {
				t.Fatalf("missing %s: %v", name, err)
			}
		}
		if issues, err := VerifyCustody(dir); err != nil || len(issues) != 0 {
			t.Fatal(issues, err)
		}
		if _, err := GenerateHTMLReport(dir); err == nil {
			t.Fatal("overwrote evidence_report.html")
		}
		if _, err := BundleEvidence(dir); err == nil {
			t.Fatal("overwrote evidence.zip")
		}
	}
	if err := os.WriteFile(input, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	if issues, err := VerifyCustody(first); err != nil || len(issues) != 1 {
		t.Fatal(issues, err)
	}
	if _, err := WriteRecoveryEvidence(root, Custody{}, expected); err == nil {
		t.Fatal("signed modified file")
	}
	if err := os.Remove(input); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteRecoveryEvidence(root, Custody{}, expected); err == nil {
		t.Fatal("silently signed a missing file")
	}
}

func TestCustodyRejectsOutOfRootInputsAndLinks(t *testing.T) {
	dir := t.TempDir()
	external := filepath.Join(t.TempDir(), "unrelated.bin")
	if err := os.WriteFile(external, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildAndWriteFromPaths(dir, Custody{}, []string{external}); err == nil {
		t.Fatal("hashed path outside output")
	}
	if err := os.Symlink(external, filepath.Join(dir, "custody.json")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := BuildAndWriteFromPaths(dir, Custody{}, nil); err == nil {
		t.Fatal("accepted symlink in place of custody.json")
	}
	if got, err := os.ReadFile(external); err != nil || string(got) != "preserve" {
		t.Fatalf("modified external file: %q, %v", got, err)
	}
}

func requireBundleTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "python3", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s missing", tool)
		}
	}
	v, err := exec.Command("openssl", "version").Output()
	if err != nil || !strings.HasPrefix(string(v), "OpenSSL ") || strings.HasPrefix(string(v), "OpenSSL 1.") {
		t.Skipf("requires OpenSSL 3+: %s", v)
	}
}

func extractTestBundle(t *testing.T, dir string) string {
	t.Helper()
	z, err := zip.OpenReader(filepath.Join(dir, "evidence.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	out := t.TempDir()
	for _, entry := range z.File {
		body, err := fs.ReadFile(z, entry.Name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, entry.Name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestBundleScriptVerifiesExactPayloadAndRejectsTampering(t *testing.T) {
	requireBundleTools(t)
	isolatedKeys(t)
	dir, err := WriteRecoveryEvidence(t.TempDir(), Custody{ToolName: "中文 <a&b> \u2028"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := extractTestBundle(t, dir)
	run := func() (string, error) {
		b, err := exec.Command("bash", filepath.Join(out, "verify.sh")).CombinedOutput()
		return string(b), err
	}
	if output, err := run(); err != nil {
		t.Fatal(output, err)
	}
	for _, file := range []string{"custody.signed.json", "signature.bin", "signed-payload.json", "public_key.pem"} {
		path := filepath.Join(out, file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		tampered := bytes.Clone(b)
		if strings.HasSuffix(file, ".json") {
			tampered = bytes.Replace(tampered, []byte("中文"), []byte("替换"), 1)
		} else {
			tampered[0]++
		}
		if err := os.WriteFile(path, tampered, 0600); err != nil {
			t.Fatal(err)
		}
		if output, err := run(); err == nil {
			t.Fatalf("accepted tampered %s: %s", file, output)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTimestampRequiresValidTSTInfo(t *testing.T) {
	digest := sha256.Sum256([]byte("manifest"))
	nonce := big.NewInt(1234)
	stamp := time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC)
	marshal := func(v any) []byte {
		data, err := asn1.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	info := marshal(struct {
		Version int
		Policy  asn1.ObjectIdentifier
		Imprint messageImprint
		Serial  *big.Int
		Time    time.Time `asn1:"generalized"`
		Nonce   *big.Int
	}{1, asn1.ObjectIdentifier{1, 2, 3}, messageImprint{pkixAlgorithmIdentifier{Algorithm: oidSHA256}, digest[:]}, big.NewInt(7), stamp, nonce})
	type encapsulated struct {
		Type    asn1.ObjectIdentifier
		Payload []byte `asn1:"explicit,tag:0"`
	}
	type sequence struct {
		Version int
		Digests []int `asn1:"set"`
		Content encapsulated
	}
	type token struct {
		Type    asn1.ObjectIdentifier
		Payload sequence `asn1:"explicit,tag:0"`
	}
	raw := marshal(struct {
		Status struct{ Code int }
		Token  token
	}{Token: token{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}, sequence{3, []int{}, encapsulated{asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 1, 4}, info}}}})
	if got, err := timestampInfo(raw, digest[:], nonce); err != nil || !got.Equal(stamp) {
		t.Fatal(got, err)
	}
	if _, err := timestampInfo(raw, digest[:], big.NewInt(123)); err == nil {
		t.Fatal("accepted nonce mismatch")
	}
	if _, err := timestampInfo(raw, []byte("other"), nonce); err == nil {
		t.Fatal("accepted digest mismatch")
	}
	if _, err := timestampInfo([]byte("<html>error</html>"), digest[:], nonce); err == nil {
		t.Fatal("accepted HTTP 200 error page")
	}
}

func TestLegacyCustodyStillVerifiesInOriginalDirectory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "old.txt")
	if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := BuildAndWriteFromPaths(dir, Custody{}, []string{file})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil || !json.Valid(raw) || bytes.Contains(raw, []byte("evidenceDir")) {
		t.Fatal(err, string(raw))
	}
	if issues, err := VerifyCustody(dir); err != nil || len(issues) > 0 {
		t.Fatal(issues, err)
	}
}
