package updater

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ControlPublicKey is a distinct public key for short-lived online policies.
// It cannot authenticate an executable. Every policy also carries the immutable
// release signed by EmbeddedPublicKey.
var ControlPublicKey string

type Manifest struct {
	Schema           int            `json:"schema"`
	Channel          string         `json:"channel"`
	Sequence         int64          `json:"sequence"`
	PublishedAt      time.Time      `json:"publishedAt"`
	ExpiresAt        time.Time      `json:"expiresAt"`
	Version          string         `json:"version"`
	MinimumVersion   string         `json:"minimumVersion,omitempty"`
	Notes            string         `json:"notes,omitempty"`
	Rollout          int            `json:"rollout"`
	Paused           bool           `json:"paused"`
	Revoked          []string       `json:"revoked,omitempty"`
	Allow            []string       `json:"allow,omitempty"`
	Deny             []string       `json:"deny,omitempty"`
	Assets           []ReleaseAsset `json:"assets"`
	Release          string         `json:"release,omitempty"`
	ReleaseSignature string         `json:"releaseSignature,omitempty"`
}

type ReleaseAsset struct {
	Product   string `json:"product"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
	Delta     *Delta `json:"delta,omitempty"`
}

const manifestLimit = 1 << 20

var (
	versionPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:-(canary|beta|rc)\.(0|[1-9][0-9]{0,8}))?$`)
	hexDigest      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	safeName       = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,180}$`)
	errManifest    = errors.New("无效的更新清单")
)

func validChannel(s string) bool { return s == "stable" || s == "canary" || s == "beta" }

func CompareRelease(a, b string) (int, error) {
	parts := func(v string) []int {
		m := versionPattern.FindStringSubmatch(v)
		if m == nil {
			return nil
		}
		x := make([]int, 5)
		for i := range x {
			x[i], _ = strconv.Atoi(m[i+1])
		}
		x[3] = slices.Index([]string{"canary", "beta", "rc", ""}, m[4])
		return x
	}
	x, y := parts(a), parts(b)
	if x == nil || y == nil {
		return 0, errManifest
	}
	return slices.Compare(x, y), nil
}

// Reject duplicate keys (including case aliases), nested ambiguity and trailing
// input before using any metadata. Signature verification covers the raw bytes.
func strictDecode(raw []byte, target any) error {
	if len(raw) == 0 || len(raw) > manifestLimit || !utf8.Valid(raw) {
		return errManifest
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var walk func(depth int) error
	walk = func(depth int) error {
		if depth > 12 {
			return errManifest
		}
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		keys := map[string]bool{}
		for dec.More() {
			if d == '{' {
				key, e := dec.Token()
				s, ok := key.(string)
				s = strings.ToLower(s)
				if e != nil || !ok || keys[s] {
					return errManifest
				}
				keys[s] = true
			}
			if e := walk(depth + 1); e != nil {
				return e
			}
		}
		_, err = dec.Token()
		return err
	}
	if walk(0) != nil {
		return errManifest
	}
	if _, err := dec.Token(); err != io.EOF {
		return errManifest
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return errManifest
	}
	return nil
}

func ParseManifest(raw []byte) (Manifest, error) {
	var m Manifest
	err := strictDecode(raw, &m)
	return m, err
}

func releaseURL(raw string) bool {
	u, e := url.Parse(raw)
	return e == nil && len(raw) < 4096 && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == "" && !strings.Contains(raw, `\`)
}

func ValidateManifest(m Manifest, now time.Time) error {
	if m.Schema != 1 || !validChannel(m.Channel) || m.Sequence <= 0 || !versionPattern.MatchString(m.Version) || m.Rollout < 0 || m.Rollout > 100 || len(m.Notes) > 32768 || len(m.Assets) < 1 || len(m.Assets) > 32 {
		return errManifest
	}
	if m.Channel == "stable" && strings.Contains(m.Version, "-") {
		return errManifest
	}
	if m.PublishedAt.IsZero() || m.PublishedAt.After(now.Add(5*time.Minute)) || !m.ExpiresAt.After(now) || !m.ExpiresAt.After(m.PublishedAt) || m.ExpiresAt.Sub(m.PublishedAt) > 366*24*time.Hour {
		return errors.New("更新清单已过期或时间无效")
	}
	if m.MinimumVersion != "" {
		cmp, e := CompareRelease(m.MinimumVersion, m.Version)
		if e != nil || cmp > 0 {
			return errManifest
		}
	}
	for _, v := range m.Revoked {
		if !versionPattern.MatchString(v) {
			return errManifest
		}
	}
	for _, ids := range [][]string{m.Allow, m.Deny} {
		for _, id := range ids {
			if !hexDigest.MatchString(id) {
				return errManifest
			}
		}
	}
	seen := map[string]bool{}
	for _, a := range m.Assets {
		key := a.Product + "/" + a.OS + "/" + a.Arch
		if seen[key] || !validProduct(a.Product) || !slices.Contains([]string{"windows", "darwin", "linux"}, a.OS) || !slices.Contains([]string{"amd64", "arm64"}, a.Arch) || !safeName.MatchString(a.Name) || !releaseURL(a.URL) || !hexDigest.MatchString(a.SHA256) || a.SizeBytes < 1 || a.SizeBytes > 1<<30 {
			return fmt.Errorf("%w: 发行包 %s", errManifest, key)
		}
		seen[key] = true
		if d := a.Delta; d != nil && (!releaseURL(d.URL) || !hexDigest.MatchString(d.SHA256) || !hexDigest.MatchString(d.BaseSHA256) || d.SizeBytes <= 0 || d.SizeBytes >= a.SizeBytes) {
			return errManifest
		}
	}
	return nil
}

func pinnedKey(s string) (ed25519.PublicKey, error) {
	if s == "" {
		return nil, errors.New("未固定更新公钥，拒绝安装")
	}
	raw, e := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if e != nil {
		raw = []byte(s)
	}
	return parseEd25519PublicKey(raw)
}

func signedRelease(raw []byte, sig string, control, historical bool, now time.Time) (Manifest, error) {
	m, e := ParseManifest(raw)
	if e != nil {
		return m, e
	}
	key, e := pinnedKey(EmbeddedPublicKey)
	if e != nil {
		return m, e
	}
	if control {
		online, err := pinnedKey(ControlPublicKey)
		if err != nil || bytes.Equal(online, key) {
			return m, errors.New("缺少独立的灰度服务公钥")
		}
		key = online
	}
	signature, e := base64.StdEncoding.DecodeString(sig)
	if e != nil || !ed25519.Verify(key, raw, signature) {
		return m, errors.New("更新清单签名无效")
	}
	if historical {
		now = m.PublishedAt
	}
	if e = ValidateManifest(m, now); e != nil {
		return m, e
	}
	if !control {
		if m.Release != "" || m.ReleaseSignature != "" {
			return m, errManifest
		}
		return m, nil
	}
	source, err := signedRelease([]byte(m.Release), m.ReleaseSignature, false, historical, now)
	if err != nil || m.Version != source.Version || m.Channel != source.Channel || !reflect.DeepEqual(source.Assets, m.Assets) || source.Paused || slices.Contains(source.Revoked, m.Version) || m.ExpiresAt.Sub(m.PublishedAt) > 24*time.Hour {
		return m, errors.New("灰度策略缺少匹配的可信发行包")
	}
	return m, nil
}

// Stable per-install cohort. Raising the percentage only adds installations.
func cohort(id, channel string) int {
	sum := sha256.Sum256([]byte(channel + "\x00" + id))
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}

func decision(m Manifest, current, id string) (eligible, required, rollback bool, reason string) {
	cmp, e := CompareRelease(m.Version, current)
	blocked := slices.Contains(m.Revoked, current)
	if e != nil || !hexDigest.MatchString(id) {
		return false, false, false, "invalid_version"
	}
	if m.Paused {
		return false, false, false, "paused"
	}
	if slices.Contains(m.Revoked, m.Version) {
		return false, false, false, "revoked"
	}
	if slices.Contains(m.Deny, id) {
		return false, false, false, "denied"
	}
	if cmp == 0 {
		return false, false, false, "current"
	}
	if cmp < 0 && !blocked {
		return false, false, false, "older"
	}
	minimum, _ := CompareRelease(m.MinimumVersion, current)
	required = blocked || minimum > 0
	if !required && !slices.Contains(m.Allow, id) && cohort(id, m.Channel) >= m.Rollout {
		return false, false, false, "outside_rollout"
	}
	return true, required, cmp < 0, "available"
}
func validProduct(s string) bool { return s == "desktop" || s == "cli" }
