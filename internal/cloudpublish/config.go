package cloudpublish

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/strictjson"
)

type target struct {
	URL     string
	AuthEnv string
	Host    string
	S3      *s3Target `json:"s3,omitempty"`
}

var (
	errConfig  = errors.New("需要三个互异的公共 HTTPS WebDAV 或区域 S3 目标、独立凭据变量名及 createOnly 确认")
	envName    = regexp.MustCompile(`^DR_DAV_[A-Z0-9_]{1,100}$`)
	dnsName    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	collection = regexp.MustCompile(`^/([a-zA-Z0-9._~-]+/)*$`)
	token      = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]+=*$`)
)

func loadTargets(path string) ([]target, error) {
	b, err := readDocument(path)
	if err != nil {
		return nil, errConfig
	}
	return parseTargets(b)
}

func readDocument(path string) ([]byte, error) {
	const limit = 16 << 10
	if !localPath(path) {
		return nil, errConfig
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errConfig
	}
	f, err := openRegular(path, info)
	if err != nil {
		return nil, errConfig
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != info.Size() || !samePathFile(path, info) {
		return nil, errConfig
	}
	return b, nil
}

func localPath(s string) bool {
	return s != "" && !disk.IsDevicePath(s) && !strings.HasPrefix(strings.ReplaceAll(s, `\`, "/"), "//")
}

func parseTargets(b []byte) ([]target, error) {
	var raw []json.RawMessage
	if !strictjson.Object(b, map[string]any{"targets": &raw}) || len(raw) != 3 {
		return nil, errConfig
	}
	out := make([]target, 3)
	hosts, envs, buckets := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, elem := range raw {
		t := &out[i]
		if !parseTarget(elem, t, envs) {
			return nil, errConfig
		}
		u, err := url.Parse(t.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || len(u.Host) > 253 || !dnsName.MatchString(u.Host) ||
			strings.HasSuffix(u.Host, ".local") || strings.HasSuffix(u.Host, ".localhost") ||
			hosts[u.Host] || !collection.MatchString(u.Path) || strings.Contains(u.Path, "/./") || strings.Contains(u.Path, "/../") ||
			t.URL != "https://"+u.Host+u.Path {
			return nil, errConfig
		}
		t.Host = u.Host
		if t.S3 != nil && !t.S3.bind(t.Host, u.Path, buckets) {
			return nil, errConfig
		}
		hosts[t.Host] = true
	}
	return out, nil
}

func validAuth(v string) bool {
	if len(v) > 8192 {
		return false
	}
	kind, value, ok := strings.Cut(v, " ")
	if !ok || !token.MatchString(value) {
		return false
	}
	switch kind {
	case "Basic":
		b, err := base64.StdEncoding.Strict().DecodeString(value)
		defer clear(b)
		user, password, found := bytes.Cut(b, []byte(":"))
		return err == nil && found && len(user) > 0 && len(password) > 0 && !bytes.ContainsAny(b, "\r\n\x00")
	case "Bearer":
		return true
	}
	return false
}

var nonpublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" ||
		(ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip)) {
		return false
	}
	for _, prefix := range nonpublic {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
