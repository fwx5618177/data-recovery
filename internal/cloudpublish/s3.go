package cloudpublish

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/strictjson"
)

const (
	s3Limit = 4 << 30 // single PUT policy, not the multipart object limit
	// S3MaxObjectBytes is 10,000 full-sized multipart segments.
	S3MaxObjectBytes = 10000 * (5 << 30)
	s3MaxObject      = S3MaxObjectBytes
)

var (
	s3Name         = regexp.MustCompile(`^DR_S3_[A-Z0-9_]{1,100}$`)
	s3Host         = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{1,61}[a-z0-9])\.s3\.([a-z]+-[a-z]+-[1-9])\.amazonaws\.com$`)
	accessID       = regexp.MustCompile(`^(AKIA|ASIA)[A-Z0-9]{16}$`)
	secretKey      = regexp.MustCompile(`^[a-zA-Z0-9/+]{40}$`)
	errCredentials = errors.New("请为所选目标设置独立有效的凭据，核对访问密钥及临时令牌变量")
	errS3Size      = errors.New("S3 单片超过 4 GiB 时请指定 --state 分段上传，最多 10000 段，每段不超过 5 GiB")
)

// Standard commercial regional virtual-hosted general-purpose buckets only.
// In particular, no global endpoint, aliases, dotted buckets or redirects.
var commercialRegions = strings.Fields(`
af-south-1 ap-east-1 ap-east-2 ap-northeast-1 ap-northeast-2 ap-northeast-3
ap-south-1 ap-south-2 ap-southeast-1 ap-southeast-2 ap-southeast-3 ap-southeast-4
ap-southeast-5 ap-southeast-6 ap-southeast-7 ca-central-1 ca-west-1
eu-central-1 eu-central-2 eu-north-1 eu-south-1 eu-south-2 eu-west-1 eu-west-2 eu-west-3
il-central-1 me-central-1 me-south-1 mx-central-1 sa-east-1 us-east-1 us-east-2 us-west-1 us-west-2`)

type s3Target struct {
	AccessKeyEnv    string
	SecretKeyEnv    string
	SessionTokenEnv string
	Region          string
}

func parseTarget(raw json.RawMessage, t *target, seen map[string]bool) bool {
	var keys map[string]json.RawMessage
	if json.Unmarshal(raw, &keys) != nil {
		return false
	}
	var createOnly bool
	fields := map[string]any{"url": &t.URL, "createOnly": &createOnly}
	if _, ok := keys["protocol"]; !ok {
		fields["authEnv"] = &t.AuthEnv
		if !strictjson.Object(raw, fields) || !createOnly || !envName.MatchString(t.AuthEnv) || seen[t.AuthEnv] {
			return false
		}
		seen[t.AuthEnv] = true
		return true
	}
	var protocol string
	s := &s3Target{}
	fields["protocol"] = &protocol
	fields["accessKeyEnv"] = &s.AccessKeyEnv
	fields["secretKeyEnv"] = &s.SecretKeyEnv
	_, temporary := keys["sessionTokenEnv"]
	if temporary {
		fields["sessionTokenEnv"] = &s.SessionTokenEnv
	}
	if !strictjson.Object(raw, fields) || !createOnly || protocol != "s3" {
		return false
	}
	names := []string{s.AccessKeyEnv, s.SecretKeyEnv}
	if temporary {
		names = append(names, s.SessionTokenEnv)
	}
	for _, name := range names {
		if !s3Name.MatchString(name) || seen[name] {
			return false
		}
		seen[name] = true
	}
	t.S3 = s
	return true
}

func (s *s3Target) bind(host, path string, buckets map[string]bool) bool {
	match := s3Host.FindStringSubmatch(host)
	if match == nil || !slices.Contains(commercialRegions, match[2]) ||
		len(path)-1+len("00000000000000000000000000000000-part-1.dr3") > 1024 {
		return false
	}
	bucket := match[1]
	if buckets[bucket] || strings.HasPrefix(bucket, "xn--") || strings.HasPrefix(bucket, "sthree-") || strings.HasPrefix(bucket, "amzn-s3-demo-") {
		return false
	}
	for _, suffix := range []string{"-s3alias", "--ol-s3", "--x-s3", "--table-s3"} {
		if strings.HasSuffix(bucket, suffix) {
			return false
		}
	}
	buckets[bucket] = true
	s.Region = match[2]
	return true
}

// Credentials never appear in the target configuration, reports or errors.
// Bind each set to its exact approved object URL before sending any request.
type authorization struct {
	endpoint string
	webdav   string
	aws      *awsCredentials
}

type awsCredentials struct{ access, secret, session, region string }

func credentials(items []Object, targets []target, env func(string) string) ([]authorization, error) {
	auth := make([]authorization, len(items))
	seen := map[string]bool{}
	for i, item := range items {
		t := targets[item.Number-1]
		auth[i].endpoint = t.URL + item.Name
		if t.S3 == nil {
			v := env(t.AuthEnv)
			if !validAuth(v) || seen[v] {
				return nil, errCredentials
			}
			auth[i].webdav = v
			seen[v] = true
			continue
		}
		c := &awsCredentials{access: env(t.S3.AccessKeyEnv), secret: env(t.S3.SecretKeyEnv), region: t.S3.Region}
		if t.S3.SessionTokenEnv != "" {
			c.session = env(t.S3.SessionTokenEnv)
			if len(c.session) > 8192 || !token.MatchString(c.session) {
				return nil, errCredentials
			}
		}
		if !accessID.MatchString(c.access) || !secretKey.MatchString(c.secret) ||
			strings.HasPrefix(c.access, "ASIA") != (c.session != "") {
			return nil, errCredentials
		}
		for _, v := range []string{c.access, c.secret, c.session} {
			if v != "" {
				if seen[v] {
					return nil, errCredentials
				}
				seen[v] = true
			}
		}
		auth[i].aws = c
	}
	return auth, nil
}

func (a authorization) apply(req *http.Request, digest string) error {
	if req.URL.Scheme != "https" || req.URL.String() != a.endpoint || req.Host != req.URL.Host || req.URL.User != nil ||
		req.URL.RawQuery != "" || req.URL.Fragment != "" || (req.Method != http.MethodGet && req.Method != http.MethodPut) {
		return errConfig
	}
	if a.aws == nil {
		if !validAuth(a.webdav) {
			return errCredentials
		}
		req.Header.Set("Authorization", a.webdav)
		return nil
	}
	if a.webdav != "" {
		return errCredentials
	}
	if req.Method == http.MethodGet {
		digest = fmt.Sprintf("%x", sha256.Sum256(nil))
	} else if req.ContentLength <= 0 || req.ContentLength > s3Limit || !lowerHex(digest, 64) || req.Header.Get("If-None-Match") != "*" {
		return errS3Size
	}
	a.aws.sign(req, digest, time.Now().UTC())
	return nil
}

func mac256(key []byte, value string) []byte {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte(value))
	return h.Sum(nil)
}

// Paths use only unreserved segments. Multipart callers generate the sorted,
// RFC 3986 encoded query locally, never from the configured endpoint.
func (c awsCredentials) sign(req *http.Request, digest string, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	req.Header.Set("X-Amz-Date", stamp)
	req.Header.Set("X-Amz-Content-Sha256", digest)
	if c.session != "" {
		req.Header.Set("X-Amz-Security-Token", c.session)
	}
	fields := map[string]string{"host": req.URL.Host}
	names := []string{"host"}
	for key, value := range req.Header {
		name := strings.ToLower(key)
		if strings.HasPrefix(name, "x-amz-") || name == "content-type" || name == "if-none-match" || name == "if-match" || name == "range" || name == "date" {
			fields[name] = strings.Join(strings.Fields(strings.Join(value, ",")), " ")
			names = append(names, name)
		}
	}
	slices.Sort(names)
	signed := strings.Join(names, ";")
	var headers strings.Builder
	for _, name := range names {
		headers.WriteString(name + ":" + fields[name] + "\n")
	}
	canonical := strings.Join([]string{req.Method, req.URL.EscapedPath(), req.URL.RawQuery, headers.String(), signed, digest}, "\n")
	scope := day + "/" + c.region + "/s3/aws4_request"
	toSign := fmt.Sprintf("AWS4-HMAC-SHA256\n%s\n%s\n%x", stamp, scope, sha256.Sum256([]byte(canonical)))
	key := []byte("AWS4" + c.secret)
	for _, part := range []string{day, c.region, "s3", "aws4_request"} {
		next := mac256(key, part)
		clear(key)
		key = next
	}
	signature := hex.EncodeToString(mac256(key, toSign))
	clear(key)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.access+"/"+scope+", SignedHeaders="+signed+", Signature="+signature)
}
