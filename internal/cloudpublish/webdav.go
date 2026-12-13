package cloudpublish

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"

	"data-recovery/internal/storageplan"
)

func transport() *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            dialPublic,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:    15 * time.Second,
		ResponseHeaderTimeout:  time.Minute,
		ExpectContinueTimeout:  time.Second,
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
	}
}

// Check the actual IP we dial, leaving SNI and certificate verification bound
// to the approved hostname. Never resolve again after checking an address.
func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	blocked := errors.New("云端目标不允许或不可达")
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || !dnsName.MatchString(host) {
		return nil, blocked
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, blocked
	}
	for _, ip := range ips {
		if !publicAddress(ip) {
			return nil, blocked
		}
	}
	dialer := net.Dialer{Timeout: 8 * time.Second}
	for _, ip := range ips {
		addr := netip.AddrPortFrom(ip.Unmap(), 443)
		conn, err := dialer.DialContext(ctx, network, addr.String())
		if err == nil {
			return conn, nil
		}
	}
	return nil, blocked
}

var (
	errRemote   = errors.New("云端请求失败，请检查目标、网络、凭据及权限")
	errConflict = errors.New("远端对象内容不符，已停止，不会覆盖或删除")
	errPut      = errors.New("未确认 云端条件创建成功，请检查远端后再试")
)

// No raw request URL, response headers, response text or server error is
// included in the caller-visible result.
func request(ctx context.Context, c *http.Client, endpoint string, auth authorization, p storageplan.Part, body io.Reader) (*http.Response, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPut
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, errRemote
	}

	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("Accept-Encoding", "identity")
	if body != nil {
		req.Header.Set("If-None-Match", "*")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Expect", "100-continue")
		req.ContentLength = p.Bytes
	}
	if err := auth.apply(req, p.SHA256); err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, errRemote
	}
	return resp, nil
}

// Bound both the file and the response body, including chunked replies.
// The trailing byte check never writes beyond the approved object size.
func copyVerified(resp *http.Response, dst io.Writer, size int64, digest string) error {
	h := sha256.New()
	if err := copyExact(resp, io.MultiWriter(dst, h), size); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != digest {
		return errConflict
	}
	return nil
}

func copyExact(resp *http.Response, dst io.Writer, size int64) error {
	if resp.ContentLength >= 0 && resp.ContentLength != size {
		return errConflict
	}
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && encoding != "identity" {
		return errRemote
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, size))
	if err != nil {
		if errors.Is(err, io.ErrShortWrite) {
			return errDestination
		}
		var pe *os.PathError
		if errors.As(err, &pe) && pe.Op == "write" {
			return errDestination
		}
		return errRemote
	}
	if n != size {
		return errConflict
	}
	var extra [1]byte
	if _, err = io.ReadFull(resp.Body, extra[:]); err != io.EOF {
		return errConflict
	}
	return nil
}

func verifyRemote(ctx context.Context, c *http.Client, endpoint string, auth authorization, p storageplan.Part) (bool, error) {
	return readObject(ctx, c, endpoint, auth, p, io.Discard)
}

func readObject(ctx context.Context, c *http.Client, endpoint string, auth authorization, p storageplan.Part, dst io.Writer) (bool, error) {
	if auth.aws != nil && p.Bytes > s3Limit {
		return readRanges(ctx, c, endpoint, auth, p, dst, 256<<20)
	}
	resp, err := request(ctx, c, endpoint, auth, p, nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return false, nil
	case http.StatusOK:
		err = copyVerified(resp, dst, p.Bytes, p.SHA256)
		return err == nil, err
	default:
		return false, errRemote
	}
}

func upload(ctx context.Context, c *http.Client, p storageplan.Part, endpoint string, auth authorization) (string, error) {
	found, err := verifyRemote(ctx, c, endpoint, auth, p)
	if err != nil {
		return "blocked", err
	}
	if found {
		return "already_verified", nil
	}
	body, err := openChecked(ctx, p)
	if err != nil {
		return "blocked", errArchive
	}
	defer body.file.Close()
	resp, err := request(ctx, c, endpoint, auth, p, body)
	if err != nil {
		return "unverified", err
	}
	_ = resp.Body.Close()
	expected := http.StatusCreated
	if auth.aws != nil {
		expected = http.StatusOK
	}
	if resp.StatusCode != expected {
		return "unverified", errPut
	}
	found, err = verifyRemote(ctx, c, endpoint, auth, p)
	if err != nil {
		return "unverified", err
	}
	if !found {
		return "unverified", errPut
	}
	return "verified", nil
}
