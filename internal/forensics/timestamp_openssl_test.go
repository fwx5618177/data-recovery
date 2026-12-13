package forensics

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Generate an ephemeral CA and timestamp signer locally. This exercises the
// DER encoding against an independent implementation, without a public TSA.
func TestTimestampRoundTripWithLocalOpenSSL(t *testing.T) {
	requireBundleTools(t)
	isolatedKeys(t)
	dir := t.TempDir()
	write := func(name, s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("openssl", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(out), err)
		}
	}
	run("req", "-new", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "2", "-subj", "/CN=Test Root", "-addext", "basicConstraints=critical,CA:true", "-keyout", "ca.key", "-out", "ca.crt")
	run("req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-subj", "/CN=Test Timestamping", "-keyout", "tsa.key", "-out", "req.csr")
	write("extensions.cnf", `basicConstraints=critical,CA:false
keyUsage=critical,digitalSignature
extendedKeyUsage=critical,timeStamping
`)
	run("x509", "-req", "-in", "req.csr", "-CA", "ca.crt", "-CAkey", "ca.key", "-days", "1", "-set_serial", "2", "-extfile", "extensions.cnf", "-out", "tsa.crt")
	write("serial", "01\n")
	write("config.cnf", `[tsa]
default_tsa=local
[local]
serial=serial
crypto_device=builtin
signer_cert=tsa.crt
signer_key=tsa.key
certs=ca.crt
signer_digest=sha256
default_policy=1.2.3.4
other_policies=1.2.3.5
digests=sha256
accuracy=secs:1
ordering=yes
tsa_name=yes
ess_cert_id_chain=no
ess_cert_id_alg=sha256
`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(io.LimitReader(r.Body, 4096))
		if err != nil || os.WriteFile(filepath.Join(dir, "query"), b, 0600) != nil {
			http.Error(w, "invalid query", 400)
			return
		}
		cmd := exec.Command("openssl", "ts", "-reply", "-config", "config.cnf", "-queryfile", "query")
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Errorf("timestamp test signer: %v", err)
			http.Error(w, "failed", 500)
			return
		}
		w.Header().Set("Content-Type", "application/timestamp-reply")
		if _, err = w.Write(out); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	signed, err := SignCustody(Custody{ToolName: "test"}, nil, []string{server.URL})
	if err != nil || signed.TSATimestamp.IsZero() || signed.TSAResponseB64 == "" {
		t.Fatalf("missing timestamp: %v", err)
	}
	raw, err := json.MarshalIndent(signed, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	write("custody.signed.json", string(raw))
	if _, err := BundleEvidence(dir); err != nil {
		t.Fatal(err)
	}
	out := extractTestBundle(t, dir)
	script := filepath.Join(out, "verify.sh")
	t.Setenv("TSA_CA_FILE", "")
	t.Setenv("TSA_CHAIN_FILE", "")
	if err := exec.Command("bash", script).Run(); err == nil {
		t.Fatal("accepted a TSA without trust roots")
	}
	t.Setenv("TSA_CA_FILE", filepath.Join(dir, "ca.crt"))
	if output, err := exec.Command("bash", script).CombinedOutput(); err != nil {
		t.Fatal(string(output), err)
	}
	if err := os.WriteFile(filepath.Join(out, "tsa_response.tsr"), []byte("unexpected reply"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("bash", script).Run(); err == nil {
		t.Fatal("accepted substituted TSR")
	}
}
