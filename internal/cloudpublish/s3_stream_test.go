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
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/storageplan"
)

func TestMultipartQuerySigning(t *testing.T) {
	// Cross-checked offline with botocore.auth.S3SigV4Auth on public example keys.
	req, err := http.NewRequestWithContext(t.Context(), "PUT", "https://bucket-two.s3.us-west-2.amazonaws.com/cold/one.dr3?partNumber=2&uploadId=abc%2Bdef%2F1%3D%3D", nil)
	if err != nil {
		t.Fatal(err)
	}
	c := awsCredentials{access: "AKIAIOSFODNN7EXAMPLE", secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", region: "us-west-2"}
	sum := sha256.Sum256([]byte("abc"))
	req.Header.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum[:]))
	c.sign(req, hex.EncodeToString(sum[:]), time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC))
	if !strings.HasSuffix(req.Header.Get("Authorization"), "Signature=7373b3bdb4b6221fc10e78c50c67e04e8ad34d3bd0dbb32aa5fa4dd28a4a21ab") {
		t.Fatal("canonical multipart query differs from reference")
	}
}

type virtualZeros struct{}

func (virtualZeros) ReadAt(b []byte, _ int64) (int, error) { clear(b); return len(b), nil }

func s3Response(status int, s string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, ContentLength: int64(len(s)), Body: io.NopCloser(strings.NewReader(s))}
}

func testAuthorization(t *testing.T) authorization {
	t.Helper()
	targets, e := parseTargets([]byte(mixedConfig))
	if e != nil {
		t.Fatal(e)
	}
	auth, e := credentials([]Object{{Number: 2, Name: "one.dr3"}}, targets, fakeCredentials)
	if e != nil {
		t.Fatal(e)
	}
	return auth[0]
}

// The long run is opt-in to avoid hashing tens of GiB on every CI run.
func TestMultipartVirtualLargeObject(t *testing.T) {
	if os.Getenv("DR_TEST_LARGE_S3") != "1" {
		t.Skip("enable the 4 GiB streaming test with DR_TEST_LARGE_S3=1")
	}
	testMultipartStream(t, s3Limit+113, 64<<20)
}

func TestMultipartStream(t *testing.T) {
	if segmentSize(s3MaxObject) != 5<<30 || segmentSize(s3Limit+1) != 64<<20 || segmentSize(10<<40) > 5<<30 {
		t.Fatal("invalid adaptive sizes")
	}
	testMultipartStream(t, (10<<20)+7, 5<<20)
}

func testMultipartStream(t *testing.T, size, step int64) {
	t.Helper()
	const uploadID = "abc+def/1=="
	const key = "<Bucket>bucket-two</Bucket><Key>cold/one.dr3</Key>"
	ctx := t.Context()
	src := virtualZeros{}
	h := sha256.New()
	if n, e := io.Copy(h, io.NewSectionReader(src, 0, size)); e != nil || n != size {
		t.Fatal(n, e)
	}
	p := storageplan.Part{Number: 2, Bytes: size, SHA256: hex.EncodeToString(h.Sum(nil))}
	dir := t.TempDir()
	binding, e := stateBinding(dir)
	if e != nil {
		t.Fatal(e)
	}
	j, e := openJournal(dir, &Report{Approval: strings.Repeat("a", 64), StateBinding: binding}, []byte(password), true)
	if e != nil {
		t.Fatal(e)
	}
	defer j.close()
	auth := testAuthorization(t)
	var sent, received int64
	count, ranges := 0, 0
	done := false
	result := sha256.New()
	remote := route(func(r *http.Request) (*http.Response, error) {
		def := r.URL.Query()
		if def.Has("uploadId") && def.Get("uploadId") != uploadID {
			t.Fatal("wrong upload ID")
		}
		switch {
		case r.Method == "POST" && def.Has("uploads"):
			if r.Header.Get("X-Amz-Checksum-Algorithm") != "SHA256" {
				t.Fatal("checksum not enabled")
			}
			return s3Response(200, "<InitiateMultipartUploadResult>"+key+"<UploadId>"+uploadID+"</UploadId></InitiateMultipartUploadResult>"), nil
		case r.Method == "PUT":
			count++
			if def.Get("partNumber") != strconv.Itoa(count) || !strings.HasSuffix(r.URL.RawQuery, "uploadId=abc%2Bdef%2F1%3D%3D") {
				t.Fatal("wrong number or escaped ID")
			}
			h := sha256.New()
			n, err := io.Copy(io.MultiWriter(h, result), r.Body)
			_ = r.Body.Close()
			sum := h.Sum(nil)
			if err != nil || n != r.ContentLength || n != min(step, size-sent) || r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum) ||
				r.Header.Get("X-Amz-Checksum-Sha256") != base64.StdEncoding.EncodeToString(sum) {
				t.Fatal("wrong streamed bytes", n, err)
			}
			sent += n
			resp := s3Response(200, "")
			resp.Header.Set("ETag", fmt.Sprintf("%q", strconv.Itoa(count)))
			resp.Header.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(sum))
			return resp, nil
		case r.Method == "POST" && def.Get("uploadId") == uploadID:
			var body struct {
				Parts []uploadedSegment `xml:"Part"`
			}
			if r.Header.Get("If-None-Match") != "*" || !strings.Contains(r.Header.Get("Authorization"), ";if-none-match;") ||
				xml.NewDecoder(r.Body).Decode(&body) != nil || len(body.Parts) != count || sent != size || hex.EncodeToString(result.Sum(nil)) != p.SHA256 {
				t.Fatal("invalid completion")
			}
			for i, row := range body.Parts {
				if row.Number != i+1 || row.ETag != fmt.Sprintf("%q", strconv.Itoa(i+1)) || row.ChecksumSHA256 == "" {
					t.Fatal("incorrect manifest")
				}
			}
			done = true
			return s3Response(200, "  \n<CompleteMultipartUploadResult>"+key+"<ETag>\"012-3\"</ETag></CompleteMultipartUploadResult>"), nil
		case r.Method == "GET" && done:
			ranges++
			signed := r.Header.Get("Authorization")
			if !strings.Contains(signed, ";range;") || received > 0 && (r.Header.Get("If-Match") != `"012-3"` || !strings.Contains(signed, ";if-match;")) {
				t.Fatal("unbound read")
			}
			n := min(256<<20, size-received)
			span := fmt.Sprintf("%d-%d", received, received+n-1)
			if r.Header.Get("Range") != "bytes="+span {
				t.Fatal("wrong read range")
			}
			resp := s3Response(206, "")
			resp.Header.Set("ETag", `"012-3"`)
			resp.Header.Set("Content-Range", fmt.Sprintf("bytes %s/%d", span, size))
			resp.ContentLength = n
			resp.Body = io.NopCloser(io.NewSectionReader(src, received, n))
			received += n
			return resp, nil
		}
		t.Fatal("unexpected external operation")
		return nil, errRemote
	})
	client := webdavClient(remote)
	m := multipartClient{ctx: ctx, client: client, auth: auth}
	if e = m.transfer(j, "", src, p, step); e != nil {
		t.Fatal(e)
	}
	var found bool
	if size > s3Limit {
		found, e = verifyRemote(ctx, client, auth.endpoint, auth, p)
	} else {
		found, e = readRanges(ctx, client, auth.endpoint, auth, p, io.Discard, 256<<20)
	}
	if !done || !found || e != nil || received != size || sent != size {
		t.Fatal(done, found, e, received)
	}
	t.Logf("streamed %d bytes via %d parts, verified in %d GET ranges", size, count, ranges)
}

func TestS3RangeAndCompletionFailClosed(t *testing.T) {
	auth := testAuthorization(t)
	p := storageplan.Part{Bytes: 6, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))}
	for _, fault := range []string{"range", "etag", "byte", "oversize", "missing"} {
		count := 0
		c := webdavClient(route(func(r *http.Request) (*http.Response, error) {
			count++
			part := s3Response(206, "abc")
			part.Header.Set("ETag", `"original"`)
			part.Header.Set("Content-Range", "bytes 0-2/6")
			if count == 2 {
				part.Body = io.NopCloser(strings.NewReader("def"))
				part.Header.Set("Content-Range", "bytes 3-5/6")
				switch fault {
				case "range":
					part.Header.Set("Content-Range", "bytes 0-2/6")
				case "etag":
					part.Header.Set("ETag", `"changed"`)
				case "byte":
					part.Body = io.NopCloser(strings.NewReader("xyz"))
				case "oversize":
					part.Body = io.NopCloser(strings.NewReader("def0"))
				case "missing":
					part.StatusCode = 404
				}
			}
			return part, nil
		}))
		var dst bytes.Buffer
		if ok, e := readRanges(t.Context(), c, auth.endpoint, auth, p, &dst, 3); e == nil || ok || count != 2 || dst.Len() > 6 {
			t.Fatal(fault, e)
		}
	}
	for _, status := range []int{200, 301, 409, 412} {
		c := webdavClient(route(func(r *http.Request) (*http.Response, error) {
			return s3Response(status, " <Error><Code>InvalidPart</Code></Error>"), nil
		}))
		m := multipartClient{ctx: t.Context(), client: c, auth: auth}
		if err := m.complete("upload", []uploadedSegment{{Number: 1}}); !errors.Is(err, errPut) {
			t.Fatal("accepted unsuccessful completion", status, err)
		}
	}
}

func TestS3CancelledBeforeRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := webdavClient(route(func(r *http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, errRemote }))
	auth := testAuthorization(t)
	m := multipartClient{ctx: ctx, client: c, auth: auth}
	if e := m.transfer(nil, "", virtualZeros{}, storageplan.Part{Bytes: 7}, 5<<20); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
