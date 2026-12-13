package cloudpublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	errSegment = errors.New("S3 分段校验失败或状态异常，未确认对象完成。请保留进度目录并核对原上传")
	errGone    = errors.New("该 S3 上传已不存在，请核对远端对象，重新上传需使用新进度目录并审批")
	errAbort   = errors.New("无法确认指定未完成上传已清理，请核对权限、进度记录和存储费用")
	validETag  = regexp.MustCompile(`^"[a-zA-Z0-9._:+/=-]{1,256}"$`)
)

func segmentSize(size int64) int64 {
	const unit = 1 << 20
	return max(64<<20, ((size+10000*unit-1)/(10000*unit))*unit)
}

type multipartClient struct {
	ctx    context.Context
	client *http.Client
	auth   authorization
}

// All requests are built from the fixed approved endpoint. The only query
// parameters are constructed below, with ASCII tokens and sorted AWS encoding.
func (m multipartClient) request(method string, q url.Values, body io.Reader, length int64, digest string) (*http.Response, error) {
	if m.auth.aws == nil || m.auth.webdav != "" || m.ctx.Err() != nil {
		return nil, errRemote
	}
	req, err := http.NewRequestWithContext(m.ctx, method, m.auth.endpoint, body)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host != req.Host || req.URL.User != nil ||
		req.URL.RawQuery != "" || req.URL.Fragment != "" || req.URL.String() != m.auth.endpoint {
		return nil, errConfig
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.URL.RawQuery = q.Encode()
	id := q.Get("uploadId")
	if id != "" && !validUploadID.MatchString(id) {
		return nil, errSegment
	}
	if body == nil {
		digest = fmt.Sprintf("%x", sha256.Sum256(nil))
	}
	if !lowerHex(digest, 64) {
		return nil, errSegment
	}
	req.ContentLength = length
	switch {
	case method == http.MethodPost && id == "" && req.URL.RawQuery == "uploads=" && body == nil:
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("X-Amz-Checksum-Algorithm", "SHA256")
	case method == http.MethodPut && id != "" && q.Get("partNumber") != "" && len(q) == 2 && body != nil && length > 0 && length <= 5<<30:
		req.Header.Set("Expect", "100-continue")
		checksum, _ := hex.DecodeString(digest)
		req.Header.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(checksum))
	case method == http.MethodPost && id != "" && len(q) == 1 && body != nil:
		req.Header.Set("Content-Type", "application/xml")
		req.Header.Set("If-None-Match", "*")
	case method == http.MethodGet && id != "" && body == nil:
	case method == http.MethodDelete && id != "" && len(q) == 1 && body == nil:
	default:
		return nil, errConfig
	}
	m.auth.aws.sign(req, digest, time.Now().UTC())
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, errRemote
	}
	return resp, nil
}

// S3 may return a 200 status followed by an XML error while completing an
// upload. Require the exact success root element and the same bucket/key.
func (m multipartClient) decode(resp *http.Response, expected any) error {
	defer resp.Body.Close()
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return errRemote
	}
	data = bytes.TrimSpace(data)
	if resp.StatusCode == http.StatusNotFound {
		var failure struct {
			XMLName xml.Name `xml:"Error"`
			Code    string
		}
		if xml.Unmarshal(data, &failure) == nil && failure.Code == "NoSuchUpload" {
			return errGone
		}
	}
	if resp.StatusCode != http.StatusOK || xml.Unmarshal(data, expected) != nil {
		return errSegment
	}
	return nil
}

func (m multipartClient) matches(bucket, key string) bool {
	u, err := url.Parse(m.auth.endpoint)
	return err == nil && strings.HasPrefix(u.Host, bucket+".s3.") && u.Path == "/"+key
}

func (m multipartClient) initiate() (string, error) {
	resp, err := m.request(http.MethodPost, url.Values{"uploads": {""}}, nil, 0, "")
	if err != nil {
		return "", errUnrecorded
	}
	var result struct {
		XMLName     xml.Name `xml:"InitiateMultipartUploadResult"`
		Bucket, Key string
		ID          string `xml:"UploadId"`
	}
	if m.decode(resp, &result) != nil || !m.matches(result.Bucket, result.Key) || !validUploadID.MatchString(result.ID) {
		return "", errUnrecorded
	}
	return result.ID, nil
}

type uploadedSegment struct {
	Number         int `xml:"PartNumber"`
	ETag           string
	ChecksumSHA256 string
}
type remoteSegment struct {
	uploadedSegment
	Size int64
}
type partPage struct {
	XMLName     xml.Name `xml:"ListPartsResult"`
	Bucket, Key string
	ID          string          `xml:"UploadId"`
	Parts       []remoteSegment `xml:"Part"`
	Truncated   *bool           `xml:"IsTruncated"`
	Next        int             `xml:"NextPartNumberMarker"`
}

func (m multipartClient) page(id string, marker int) (partPage, error) {
	var out partPage
	q := url.Values{"uploadId": {id}}
	if marker > 0 {
		q.Set("part-number-marker", strconv.Itoa(marker))
	}
	resp, err := m.request(http.MethodGet, q, nil, 0, "")
	if err != nil {
		return out, err
	}
	if err = m.decode(resp, &out); err != nil {
		return out, err
	}
	if out.ID != id || !m.matches(out.Bucket, out.Key) || len(out.Parts) > 1000 || out.Truncated == nil {
		return out, errSegment
	}
	return out, nil
}

// Validate every remote record against an independently calculated local
// segment. Never rewrite an uploaded part number whose bytes disagree.
func (m multipartClient) resume(id string, parts []uploadedSegment, total, step int64) error {
	marker := 0
	for {
		page, err := m.page(id, marker)
		if err != nil {
			return err
		}
		last := marker
		for _, p := range page.Parts {
			if p.Number <= last || p.Number > len(parts) || !validETag.MatchString(p.ETag) ||
				p.Size != min(step, total-int64(p.Number-1)*step) || p.ChecksumSHA256 != parts[p.Number-1].ChecksumSHA256 {
				return errSegment
			}
			parts[p.Number-1].ETag = p.ETag
			last = p.Number
		}
		if !*page.Truncated {
			return nil
		}
		if page.Next != last || last <= marker || last >= len(parts) {
			return errSegment
		}
		marker = last
	}
}

func (m multipartClient) send(id string, p *uploadedSegment, b io.Reader, length int64, digest string) error {
	q := url.Values{"uploadId": {id}, "partNumber": {strconv.Itoa(p.Number)}}
	resp, err := m.request(http.MethodPut, q, b, length, digest)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	etag := resp.Header.Get("ETag")
	if resp.StatusCode != http.StatusOK || !validETag.MatchString(etag) || resp.Header.Get("X-Amz-Checksum-Sha256") != p.ChecksumSHA256 {
		return errSegment
	}
	p.ETag = etag
	return nil
}

func (m multipartClient) complete(id string, parts []uploadedSegment) error {
	payload, err := xml.Marshal(struct {
		XMLName xml.Name          `xml:"http://s3.amazonaws.com/doc/2006-03-01/ CompleteMultipartUpload"`
		Parts   []uploadedSegment `xml:"Part"`
	}{Parts: parts})
	if err != nil {
		return errSegment
	}
	resp, err := m.request(http.MethodPost, url.Values{"uploadId": {id}}, bytes.NewReader(payload), int64(len(payload)), fmt.Sprintf("%x", sha256.Sum256(payload)))
	if err != nil {
		return err
	}
	var result struct {
		XMLName           xml.Name `xml:"CompleteMultipartUploadResult"`
		Bucket, Key, ETag string
	}
	if m.decode(resp, &result) != nil || !m.matches(result.Bucket, result.Key) || !validETag.MatchString(result.ETag) {
		return errPut
	}
	return nil
}

func (m multipartClient) abort(id string) error {
	if _, err := m.page(id, 0); err != nil {
		if errors.Is(err, errGone) {
			return nil
		}
		return errAbort
	}
	resp, err := m.request(http.MethodDelete, url.Values{"uploadId": {id}}, nil, 0, "")
	if err != nil {
		return errAbort
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return errAbort
	}
	// In-flight parts can outlive a successful AbortMultipartUpload. Do not
	// report a confirmed cleanup until the exact upload can no longer be listed.
	if _, err = m.page(id, 0); !errors.Is(err, errGone) {
		return errAbort
	}
	return nil
}
