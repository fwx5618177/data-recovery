package forensics

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// BundleEvidence also accepts legacy signed manifests located in outputDir.
func BundleEvidence(outputDir string) (string, error) {
	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := bundleEvidence(root); err != nil {
		return "", err
	}
	return filepath.Join(outputDir, "evidence.zip"), nil
}

func bundleEvidence(root *os.Root) error {
	raw, err := root.ReadFile("custody.signed.json")
	if err != nil {
		return err
	}
	if err := VerifySignedCustody(raw); err != nil {
		return err
	}
	var signed SignedCustody
	if err := json.Unmarshal(raw, &signed); err != nil {
		return err
	}
	payload, err := signedPayload(signed)
	if err != nil {
		return err
	}
	key, err := base64.StdEncoding.DecodeString(signed.SignaturePublicKey)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKIXPublicKey(ed25519.PublicKey(key))
	if err != nil {
		return err
	}
	signature, err := base64.StdEncoding.DecodeString(signed.Signature)
	if err != nil {
		return err
	}
	// Include exactly the bytes originally signed. Verifiers don't need to
	// duplicate Go's omitempty rules, HTML escaping, or time serialization.
	type attachment struct {
		name string
		data []byte
	}
	entries := []attachment{
		{"custody.signed.json", raw},
		{"signed-payload.json", payload},
		{"signature.bin", signature},
		{"public_key.pem", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})},
		{"verify.sh", []byte(verifyScript)},
		{"README.txt", []byte(bundleReadme)},
	}
	if signed.TSAResponseB64 != "" {
		tsr, err := base64.StdEncoding.DecodeString(signed.TSAResponseB64)
		if err != nil {
			return err
		}
		entries = append(entries, attachment{"tsa_response.tsr", tsr})
	}
	return writeExclusive(root, "evidence.zip", func(out io.Writer) error {
		zw := zip.NewWriter(out)
		for _, entry := range entries {
			w, err := zw.Create(entry.name)
			if err != nil {
				return errors.Join(err, zw.Close())
			}
			if _, err := w.Write(entry.data); err != nil {
				return errors.Join(fmt.Errorf("打包 %s: %w", entry.name, err), zw.Close())
			}
		}
		return zw.Close()
	})
}

const verifyScript = `#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"
python3 - <<'PY'
import base64, json, pathlib, subprocess

def unique(items):
    data = dict(items)
    if len(data) != len(items):
        raise SystemExit('重复的 JSON 字段')
    return data

def load(name):
    return json.loads(pathlib.Path(name).read_bytes(), object_pairs_hook=unique)

manifest = load('custody.signed.json')
payload = load('signed-payload.json')
pub = base64.b64decode(manifest['signaturePublicKey'], validate=True)
der = subprocess.check_output(['openssl', 'pkey', '-pubin', '-in', 'public_key.pem', '-outform', 'DER'])
if len(pub) != 32 or der != bytes.fromhex('302a300506032b6570032100') + pub:
    raise SystemExit('公钥不匹配')
if base64.b64decode(manifest.pop('signature'), validate=True) != pathlib.Path('signature.bin').read_bytes():
    raise SystemExit('签名不匹配')
tsa = manifest.pop('tsaResponseB64', None)
url = manifest.pop('tsaUrl', None)
when = manifest.get('tsaTimestamp')
manifest['tsaTimestamp'] = '0001-01-01T00:00:00Z'
if json.dumps(manifest, sort_keys=True) != json.dumps(payload, sort_keys=True):
    raise SystemExit('清单内容与签名载荷不一致')
tsr = pathlib.Path('tsa_response.tsr')
if tsa:
    if not url or not when or base64.b64decode(tsa, validate=True) != tsr.read_bytes():
        raise SystemExit('时间戳响应不匹配')
elif tsr.exists() or url or when != manifest['tsaTimestamp']:
    raise SystemExit('时间戳信息缺失或不一致')
PY

openssl pkeyutl -verify -pubin -inkey public_key.pem -rawin -in signed-payload.json -sigfile signature.bin
echo '签名与清单一致。请另行核对公钥指纹。'
if [ -f tsa_response.tsr ]; then
    : "${TSA_CA_FILE:?请通过 TSA_CA_FILE 指定独立获得的可信 CA 证书文件}"
    args=(-CAfile "$TSA_CA_FILE")
    if [ -n "${TSA_CHAIN_FILE:-}" ]; then args+=(-untrusted "$TSA_CHAIN_FILE"); fi
    openssl ts -verify -data signed-payload.json -in tsa_response.tsr "${args[@]}"
    openssl ts -reply -in tsa_response.tsr -text
else
    echo '未附外部时间戳，本次只校验了清单和签名。'
fi
`

const bundleReadme = `DataRecovery 取证包

在可信环境中解压，先审阅脚本，使用 Bash、Python 3 和 OpenSSL 3 或更新版本运行
  bash verify.sh

脚本核对 custody.signed.json 与 signed-payload.json 的内容、公钥及 Ed25519 签名。
若含 tsa_response.tsr，请使用独立获得的可信 TSA 根证书，可另指定中间证书链
  TSA_CA_FILE=/trusted/root.pem TSA_CHAIN_FILE=/trusted/chain.pem bash verify.sh
时间以 OpenSSL 验证后的响应为准。清单中的 TSA 地址及显示时间属于附加信息。

本包只包含清单和验证材料。原始恢复文件需另行保管并按清单校验 SHA-256。
自签名只能证明签名与公钥匹配。请通过独立渠道确认签名者的公钥指纹。
`
