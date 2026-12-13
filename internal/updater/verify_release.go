package updater

// Legacy SHA256SUMS verification also requires an independently pinned key.
// Installation uses the signed release manifest and VerifyPending.
import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// EmbeddedPublicKey 是编译时通过 -ldflags 注入的 **代码内 pin** 的 Ed25519 公钥（PEM）。
// 缺少公钥时拒绝验签。
// 生产发布前 build 命令：
//
//	go build -ldflags "-X data-recovery/internal/updater.EmbeddedPublicKey=$(base64 < pubkey.pem)"
//
// 或直接把 PEM 文本 embedded 进来（不用 -ldflags）。
var EmbeddedPublicKey = ""

// VerifySumsSignatureFromRelease 下载并验证 SHA256SUMS.txt 的 Ed25519 签名。
// 成功返回 nil；签名文件不存在或校验失败返回 error（调用方决定是否阻塞 apply）。
func VerifySumsSignatureFromRelease(ctx context.Context, owner, repo, version string) error {
	if owner == "" || repo == "" {
		return fmt.Errorf("owner/repo 未配置")
	}
	tag := version
	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	baseURL := fmt.Sprintf("https://github.com/%s/%s/releases/download/%s", owner, repo, tag)

	// 1. 下载 SHA256SUMS.txt
	sumsBytes, err := fetchFile(ctx, baseURL+"/SHA256SUMS.txt")
	if err != nil {
		return fmt.Errorf("获取 SHA256SUMS.txt: %w", err)
	}
	// 2. 下载 .sig
	sigBytes, err := fetchFile(ctx, baseURL+"/SHA256SUMS.txt.sig")
	if err != nil {
		return fmt.Errorf("获取签名: %w", err)
	}
	pubBytes, err := pinnedKey(EmbeddedPublicKey)
	if err != nil {
		return err
	}
	// 4. 验签
	if err := VerifySHA256SUMSSignature(sumsBytes, sigBytes, pubBytes); err != nil {
		return fmt.Errorf("Ed25519 签名验证失败: %w", err)
	}
	return nil
}

// fetchFile GET 任意 URL，返回完整 body（限 1MB 防异常大文件）
func fetchFile(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// SHA256SUMS.txt 通常 < 10KB；防巨文件攻击
	const maxSize = 1 << 20 // 1 MB
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize))
	if err != nil {
		return nil, err
	}
	if len(body) == maxSize {
		return nil, fmt.Errorf("文件超 1MB 异常")
	}
	return body, nil
}
