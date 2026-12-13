package updater

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

// VerifySHA256SUMSSignature 用 Ed25519 公钥验证 SHA256SUMS.txt 签名。
//
// 参数:
//
//	sumsContent: SHA256SUMS.txt 的原字节内容
//	signature:   SHA256SUMS.txt.sig 的原字节（Ed25519 raw 64-byte signature）
//	publicKey:   Ed25519 公钥（PEM 编码或 raw 32 字节）
//
// 返回: 签名合法 nil；不合法 error。
func VerifySHA256SUMSSignature(sumsContent, signature, publicKey []byte) error {
	pub, err := parseEd25519PublicKey(publicKey)
	if err != nil {
		return fmt.Errorf("解析公钥失败: %w", err)
	}
	if len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("签名长度错 %d (需 %d)", len(signature), ed25519.SignatureSize)
	}
	if !ed25519.Verify(pub, sumsContent, signature) {
		return fmt.Errorf("Ed25519 签名校验失败 —— SHA256SUMS 可能被篡改")
	}
	return nil
}

// parseEd25519PublicKey 支持 PEM 或 raw 32-byte 两种公钥格式
func parseEd25519PublicKey(data []byte) (ed25519.PublicKey, error) {
	// 尝试 raw 32 字节
	if len(data) == ed25519.PublicKeySize {
		return ed25519.PublicKey(data), nil
	}
	// 尝试 PEM "PUBLIC KEY" / "ED25519 PUBLIC KEY" block
	block, rest := pem.Decode(bytes.TrimSpace(data))
	if block == nil || len(rest) != 0 {
		return nil, fmt.Errorf("PEM decode 失败")
	}
	// Block.Bytes 对 Ed25519 公钥可能是 DER-encoded SubjectPublicKeyInfo 或 raw
	// 先尝试 raw（Block.Bytes 长度 == 32）
	if len(block.Bytes) == ed25519.PublicKeySize {
		return ed25519.PublicKey(block.Bytes), nil
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if pub, ok := key.(ed25519.PublicKey); err == nil && ok {
		return pub, nil
	}
	return nil, fmt.Errorf("无效的 Ed25519 公钥")
}

// IsVersionNewer 严格语义化版本比较 + rollback 防护
//
// 返回 true 表示 "new" 真的比 "current" 新（审计单调）。
// 仅接受 vMAJOR.MINOR.PATCH[+...] 格式；解析失败返回 false（拒绝应用未知格式版本）。
//
// 与 CheckLatest 的 isNewerSemver 区别：这里额外拒绝 downgrade
// （即使 new < current 也返回 false，不像 CheckLatest 只问"是不是相等"）
func IsVersionNewer(current, new string) bool {
	c, ok := parseSemverTriple(current)
	if !ok {
		return false
	}
	n, ok := parseSemverTriple(new)
	if !ok {
		return false
	}
	for i := 0; i < 3; i++ {
		if n[i] > c[i] {
			return true
		}
		if n[i] < c[i] {
			return false
		}
	}
	return false // 相等不算 newer
}
