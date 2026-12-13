package forensics

// A locally signed manifest may carry a detached RFC 3161 response.
// The request path checks status, nonce and imprint. Use the bundle verifier
// and independently trusted certificates to validate the TSA signature.
import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// DefaultTSAURLs 公共 RFC 3161 TSA 服务（按可用性排序）
var DefaultTSAURLs = []string{
	"https://freetsa.org/tsr",        // 免费，CAcert 背书
	"https://timestamp.digicert.com", // 商用，高可用（Authenticode 代码签名同 TSA）
	"https://timestamp.sectigo.com",  // 商用替代
}

// SignedCustody 扩展 Custody，加签名 + 时间戳字段
type SignedCustody struct {
	Custody                      // 嵌入原结构
	SignaturePublicKey string    `json:"signaturePublicKey,omitempty"` // ed25519 公钥 base64
	SignatureScheme    string    `json:"signatureScheme,omitempty"`    // "ed25519"
	Signature          string    `json:"signature,omitempty"`          // base64 ed25519 signature over manifest
	TSAURL             string    `json:"tsaUrl,omitempty"`             // 用的 TSA 服务
	TSAResponseB64     string    `json:"tsaResponseB64,omitempty"`     // base64 TimeStampResp ASN.1 DER
	TSATimestamp       time.Time `json:"tsaTimestamp,omitempty"`       // 从 TST 提出的时间（方便人类读）
}

// ----------------------------------------------------------------------
// 密钥管理
// ----------------------------------------------------------------------

// KeyPaths 返回本机 key pair 的保存位置。keysDir 为空时用 $CONFIG_DIR/keys
func KeyPaths(keysDir string) (privPath, pubPath string, err error) {
	if keysDir == "" {
		configDir, e := os.UserConfigDir()
		if e != nil {
			return "", "", fmt.Errorf("无法定位用户配置目录: %w", e)
		}
		keysDir = filepath.Join(configDir, "DataRecoveryMaster", "keys")
	}
	if err := os.MkdirAll(keysDir, 0o700); err != nil {
		return "", "", fmt.Errorf("创建 keys 目录失败 %s: %w", keysDir, err)
	}
	return filepath.Join(keysDir, "forensics_ed25519.priv"),
		filepath.Join(keysDir, "forensics_ed25519.pub"), nil
}

// EnsureKeyPair 首次调用生成 key pair，之后读出来。返回 (pub, priv, error)。
// 生产环境应换成 HSM / KMS；此实现仅供本机自签证据链。
func EnsureKeyPair(keysDir string) (ed25519.PublicKey, ed25519.PrivateKey, error) {
	privPath, pubPath, err := KeyPaths(keysDir)
	if err != nil {
		return nil, nil, err
	}
	// Read and create through the same confined directory. Never truncate an
	// existing key, including when another process wins first-time creation.
	root, err := os.OpenRoot(filepath.Dir(privPath))
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if pkBytes, err := root.ReadFile(filepath.Base(privPath)); err == nil {
		block, _ := pem.Decode(pkBytes)
		if block == nil {
			return nil, nil, fmt.Errorf("私钥 PEM 格式损坏: %s", privPath)
		}
		priv := ed25519.PrivateKey(block.Bytes)
		if len(priv) != ed25519.PrivateKeySize {
			return nil, nil, fmt.Errorf("私钥长度不对: got %d want %d", len(priv), ed25519.PrivateKeySize)
		}
		if !bytes.Equal(ed25519.NewKeyFromSeed(priv.Seed()), priv) {
			return nil, nil, errors.New("本机取证私钥不一致")
		}
		pub := priv.Public().(ed25519.PublicKey)
		return pub, priv, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	// 生成新的
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("生成 ed25519 key pair: %w", err)
	}
	privPem := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PRIVATE KEY", Bytes: priv})
	pubPem := pem.EncodeToMemory(&pem.Block{Type: "ED25519 PUBLIC KEY", Bytes: pub})
	if err := writeBytes(root, filepath.Base(privPath), privPem); err != nil {
		return nil, nil, fmt.Errorf("写入私钥失败: %w", err)
	}
	if err := writeBytes(root, filepath.Base(pubPath), pubPem); err != nil {
		return nil, nil, fmt.Errorf("写入公钥失败: %w", err)
	}
	return pub, priv, nil
}

// ----------------------------------------------------------------------
// Manifest 签名
// ----------------------------------------------------------------------

// SignCustody 在已填 hash chain 的 Custody 基础上签名 + 申请时间戳。
//
// 这是 LocalEd25519Signer 的 wrapper，向后兼容老调用点。
// 新代码建议直接用 SignCustodyWithSigner 传任意 Signer（HSM / KMS / external CLI）。
//
// privKey 为 nil 时从 $CONFIG_DIR/keys 读（或首次生成）。
// tsaURLs 为 nil 时用 DefaultTSAURLs 依次尝试；全部失败 TST 字段留空（签名仍完成）。
func SignCustody(c Custody, privKey ed25519.PrivateKey, tsaURLs []string) (*SignedCustody, error) {
	if privKey == nil {
		_, pk, err := EnsureKeyPair("")
		if err != nil {
			return nil, err
		}
		privKey = pk
	}
	signer := &LocalEd25519Signer{priv: privKey}
	return signCustodyCanonical(c, signer, tsaURLs)
}

// signCustodyCanonical 是 SignCustody 和 SignCustodyWithSigner 共用的核心实现。
//
// 所有签名后端走同一 canonical 序列化路径，确保 verify 端不论后端都能用
// "重 marshal → 比对 signature" 的统一算法。
//
// 步骤：
//  1. base custody（清空 hash + signature 相关字段）→ MarshalIndent → sha256 → ManifestSHA256
//  2. 装 SignedCustody.SignaturePublicKey + SignatureScheme（来自 signer）
//  3. 再次 MarshalIndent（含 ManifestSHA256 + pub + scheme，但 Signature / TSA 仍空）→ signBytes
//  4. signer.Sign(signBytes) → Signature
//  5. 可选 TSA timestamp
func signCustodyCanonical(c Custody, signer Signer, tsaURLs []string) (*SignedCustody, error) {
	if signer == nil {
		return nil, fmt.Errorf("signer 为 nil")
	}
	pub, err := signer.PublicKey()
	if err != nil {
		return nil, fmt.Errorf("读公钥: %w", err)
	}

	c.ManifestSHA256, err = manifestDigest(c)
	if err != nil {
		return nil, err
	}

	signed := SignedCustody{Custody: c}
	signed.SignaturePublicKey = base64.StdEncoding.EncodeToString(pub)
	signed.SignatureScheme = signer.Scheme()
	signBytes, err := signedPayload(signed)
	if err != nil {
		return nil, fmt.Errorf("marshal for sign: %w", err)
	}
	sig, err := signer.Sign(signBytes)
	if err != nil {
		return nil, fmt.Errorf("signer.Sign: %w", err)
	}
	signed.Signature = base64.StdEncoding.EncodeToString(sig)

	// 申请 TSA 时间戳（签名内容的 sha256 作为 messageImprint）
	if tsaURLs == nil {
		tsaURLs = DefaultTSAURLs
	}
	if tsaResp, tsaURL, tstTime, err := requestTimestampWithFallback(signBytes, tsaURLs); err == nil {
		signed.TSAURL = tsaURL
		signed.TSAResponseB64 = base64.StdEncoding.EncodeToString(tsaResp)
		signed.TSATimestamp = tstTime
	}
	// TSA 失败不 fatal — 签名本身已足够

	return &signed, nil
}

func signedPayload(s SignedCustody) ([]byte, error) {
	s.Signature = ""
	s.TSAURL = ""
	s.TSAResponseB64 = ""
	s.TSATimestamp = time.Time{}
	return json.MarshalIndent(s, "", "  ")
}

// VerifySignedCustody 验证签名（不校验 TSA 响应 —— 让用户用 openssl ts -verify）
func VerifySignedCustody(data []byte) error {
	var signed SignedCustody
	if err := json.Unmarshal(data, &signed); err != nil {
		return fmt.Errorf("unmarshal manifest: %w", err)
	}
	pub, err := base64.StdEncoding.DecodeString(signed.SignaturePublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("公钥解码失败")
	}
	sig, err := base64.StdEncoding.DecodeString(signed.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("签名解码失败")
	}
	if digest, err := manifestDigest(signed.Custody); err != nil || digest != signed.ManifestSHA256 {
		return errors.New("清单摘要错误")
	}
	canonical, err := signedPayload(signed)
	if err != nil {
		return fmt.Errorf("marshal for verify: %w", err)
	}
	if !ed25519.Verify(pub, canonical, sig) {
		return fmt.Errorf("签名校验失败 — 证据可能被篡改")
	}
	return nil
}

// ----------------------------------------------------------------------
// RFC 3161 时间戳客户端
// ----------------------------------------------------------------------

// TimeStampReq ASN.1 结构（RFC 3161 2.4.1）
type timeStampReq struct {
	Version        int
	MessageImprint messageImprint
	Nonce          *big.Int `asn1:"optional"`
	CertReq        bool     `asn1:"optional"`
}

type messageImprint struct {
	HashAlgorithm pkixAlgorithmIdentifier
	HashedMessage []byte
}

type pkixAlgorithmIdentifier struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

// OID sha256 (2.16.840.1.101.3.4.2.1)
var oidSHA256 = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}

func requestTimestampWithFallback(content []byte, tsaURLs []string) ([]byte, string, time.Time, error) {
	digest := sha256.Sum256(content)
	var lastErr error
	for _, url := range tsaURLs {
		resp, t, err := requestTimestamp(digest[:], url)
		if err == nil {
			return resp, url, t, nil
		}
		lastErr = err
	}
	return nil, "", time.Time{}, fmt.Errorf("所有 TSA 都失败: %w", lastErr)
}

func requestTimestamp(digest []byte, tsaURL string) ([]byte, time.Time, error) {
	nonce, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, time.Time{}, err
	}
	req := timeStampReq{
		Version: 1,
		MessageImprint: messageImprint{
			HashAlgorithm: pkixAlgorithmIdentifier{
				Algorithm:  oidSHA256,
				Parameters: asn1.RawValue{Tag: asn1.TagNull, Bytes: nil, FullBytes: []byte{5, 0}},
			},
			HashedMessage: digest,
		},
		Nonce: nonce, CertReq: true,
	}
	reqDER, err := asn1.Marshal(req)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("ASN.1 marshal TSR: %w", err)
	}

	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	httpReq, err := http.NewRequest("POST", tsaURL, bytes.NewReader(reqDER))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("new http req: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/timestamp-query")
	httpReq.Header.Set("User-Agent", "DataRecoveryMaster/1.0 (RFC3161 client)")

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("POST %s: %w", tsaURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("TSA %s 返回 %d", tsaURL, resp.StatusCode)
	}
	const maxResponse = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("读 TSA resp: %w", err)
	}
	if len(body) > maxResponse {
		return nil, time.Time{}, errors.New("TSA 响应过大")
	}
	stamp, err := timestampInfo(body, digest, nonce)
	if err != nil {
		return nil, time.Time{}, err
	}
	return body, stamp, nil
}

// Decode just the signed TSTInfo content. Trust in its signature and signer
// is decided separately by openssl ts -verify with the recipient's trust store.
func timestampInfo(raw, digest []byte, nonce *big.Int) (time.Time, error) {
	var response struct {
		Status struct{ Code int }
		Token  struct {
			Type   asn1.ObjectIdentifier
			Signed struct {
				Version int
				Digests asn1.RawValue
				Content struct {
					Type    asn1.ObjectIdentifier
					Payload []byte `asn1:"explicit,tag:0"`
				}
			} `asn1:"explicit,tag:0"`
		}
	}
	tok := &response.Token
	if rest, err := asn1.Unmarshal(raw, &response); err != nil || len(rest) != 0 ||
		(response.Status.Code != 0 && response.Status.Code != 1) ||
		!tok.Type.Equal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}) ||
		!tok.Signed.Content.Type.Equal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 16, 1, 4}) {
		return time.Time{}, errors.New("无效或被拒绝的 TSA 响应")
	}
	var info struct {
		Version  int
		Policy   asn1.ObjectIdentifier
		Imprint  messageImprint
		Serial   *big.Int
		GenTime  time.Time `asn1:"generalized"`
		Accuracy struct{}  `asn1:"optional"`
		Ordering bool      `asn1:"optional"`
		Nonce    *big.Int  `asn1:"optional"`
	}
	if rest, err := asn1.Unmarshal(tok.Signed.Content.Payload, &info); err != nil || len(rest) != 0 ||
		info.Version != 1 || info.GenTime.IsZero() || !info.Imprint.HashAlgorithm.Algorithm.Equal(oidSHA256) ||
		!bytes.Equal(info.Imprint.HashedMessage, digest) ||
		nonce != nil && (info.Nonce == nil || info.Nonce.Cmp(nonce) != 0) {
		return time.Time{}, errors.New("TSA 响应与请求不匹配")
	}
	return info.GenTime.UTC(), nil
}
