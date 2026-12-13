package cloudpublish

import (
	"bytes"
	"context"
	"crypto/sha256"
	"data-recovery/internal/storageplan"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPublishResumeAndApprovedAbort(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(fmt.Sprintf("abort=%t", abort), func(t *testing.T) { testResume(t, abort) })
	}
}

func testResume(t *testing.T, abort bool) {
	t.Helper()
	parts, cfg, local := fixture(t)
	state := t.TempDir()
	write(t, cfg, []byte(mixedConfig))
	noCredentials := func(string) string { t.Fatal("unexpected credential access"); return "" }
	offline := route(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected outbound request")
		return nil, errRemote
	})
	call := func(approval string, n int, rt http.RoundTripper, env func(string) string) (*Report, error) {
		return publish(t.Context(), parts, cfg, []byte(password), approval, state, n, rt, env)
	}
	preview, e := call("", 0, offline, noCredentials)
	if e != nil || preview.StateBinding == "" || preview.Parts[0].SegmentBytes != 0 || preview.Parts[1].SegmentBytes != 64<<20 {
		t.Fatal(preview, e)
	}
	if entries, e := os.ReadDir(state); e != nil || len(entries) > 0 {
		t.Fatal("preview wrote state", e)
	}
	if _, e = call(strings.Repeat("0", 64), 0, offline, noCredentials); e == nil {
		t.Fatal("bad approval")
	}
	// An accepted part may be stored even if the client loses its response.
	// The next process must discover, authenticate and skip it.
	var mu sync.Mutex
	const id = "authorized+upload/a=="
	var started, stored, complete, removed bool
	var writes, deletes int
	remote := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		i := -1
		for idx, item := range preview.Parts {
			if item.Host == r.Host && strings.HasSuffix(r.URL.Path, "/"+item.Name) {
				i = idx
			}
		}
		if i < 0 {
			t.Error("wrong target")
			w.WriteHeader(403)
			return
		}
		p := local.Parts[i]
		b, e := os.ReadFile(p.Path)
		if e != nil {
			t.Error(e)
			return
		}
		if r.Method == "GET" && r.URL.RawQuery == "" {
			if i != 1 || complete {
				_, _ = w.Write(b)
			} else {
				w.WriteHeader(404)
			}
			return
		}
		if i != 1 {
			t.Error("only part 2 can change")
			return
		}
		key := "<Bucket>bucket-two</Bucket><Key>" + strings.TrimPrefix(r.URL.Path, "/") + "</Key>"
		info := key + "<UploadId>" + id + "</UploadId>"
		sum := sha256.Sum256(b)
		checksum := base64.StdEncoding.EncodeToString(sum[:])
		q := r.URL.Query()
		if r.Method == "POST" && r.URL.RawQuery == "uploads=" {
			if started {
				t.Error("duplicate initiation")
			}
			started = true
			_, _ = fmt.Fprint(w, "<InitiateMultipartUploadResult>"+info+"</InitiateMultipartUploadResult>")
			return
		}
		if !started || q.Get("uploadId") != id {
			t.Error("unapproved ID")
			return
		}
		switch r.Method {
		case "PUT":
			writes++
			data, e := io.ReadAll(r.Body)
			if e != nil || !bytes.Equal(data, b) || q.Get("partNumber") != "1" || stored || r.Header.Get("X-Amz-Checksum-Sha256") != checksum {
				t.Error("wrong upload")
			}
			stored = true
			w.WriteHeader(503)
		case "GET":
			if removed {
				w.WriteHeader(404)
				_, _ = fmt.Fprint(w, "<Error><Code>NoSuchUpload</Code></Error>")
				return
			}
			_, _ = fmt.Fprintf(w, "<ListPartsResult>%s<IsTruncated>false</IsTruncated><Part><PartNumber>1</PartNumber><ETag>\"tag\"</ETag><Size>%d</Size><ChecksumSHA256>%s</ChecksumSHA256></Part></ListPartsResult>", info, len(b), checksum)
		case "POST":
			body, e := io.ReadAll(r.Body)
			if abort || e != nil || !stored || r.Header.Get("If-None-Match") != "*" || !bytes.Contains(body, []byte(checksum)) {
				t.Error("unexpected completion")
			}
			complete = true
			_, _ = fmt.Fprint(w, "<CompleteMultipartUploadResult>"+key+"<ETag>\"tag-1\"</ETag></CompleteMultipartUploadResult>")
		case "DELETE":
			deletes++
			if !abort || len(q) != 1 || complete {
				t.Error("unsafe deletion")
			}
			removed = true
			w.WriteHeader(204)
		default:
			t.Error("wrong operation")
		}
	})
	report, e := call(preview.Approval, 0, remote, fakeCredentials)
	if e == nil || report == nil || report.Status != "incomplete" || report.Parts[1].Status != "unverified" {
		t.Fatal(report, e)
	}
	name := filepath.Join(state, "s3-part-2.upload")
	sealed, e := os.ReadFile(name)
	if e != nil {
		t.Fatal(e)
	}
	data, _ := json.Marshal(report)
	for _, secret := range []string{id, password, local.Parts[1].Path, fakeCredentials("DR_S3_B_SECRET"), fakeCredentials("DR_S3_B_ACCESS")} {
		if bytes.Contains(sealed, []byte(secret)) || bytes.Contains(data, []byte(secret)) {
			t.Fatal("sensitive publication data persisted")
		}
	}
	damaged := bytes.Clone(sealed)
	damaged[len(damaged)-1] ^= 1
	write(t, name, damaged)
	if _, e := call(preview.Approval, 0, offline, noCredentials); !errors.Is(e, errJournal) {
		t.Fatal("modified journal accepted", e)
	}
	write(t, name, sealed)
	if abort {
		if _, e = call(preview.Approval, 2, offline, noCredentials); e == nil {
			t.Fatal("publish approval authorized abort")
		}
		plan, e := call("", 2, offline, noCredentials)
		if e != nil || plan.Status != "abort_preview" || plan.AbortPart != 2 || plan.Approval == preview.Approval || plan.UploadSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(id))) {
			t.Fatal(plan, e)
		}
		if _, e = call(plan.Approval, 3, offline, noCredentials); e == nil {
			t.Fatal("allowed abort of unrelated session")
		}
		if _, e = call(plan.Approval, 0, offline, noCredentials); e == nil {
			t.Fatal("abort approval authorized publish")
		}
		got, e := call(plan.Approval, 2, remote, func(s string) string {
			if !strings.HasPrefix(s, "DR_S3_B_") {
				t.Fatal("unrelated credential access")
			}
			return fakeCredentials(s)
		})
		if e != nil || got.Status != "aborted" {
			t.Fatal(got, e)
		}
	} else {
		got, e := call(preview.Approval, 0, remote, fakeCredentials)
		if e != nil || got.Status != "verified" {
			t.Fatal(got, e)
		}
		b, _ := json.Marshal(got)
		receipt := filepath.Join(t.TempDir(), "v2.json")
		write(t, receipt, b)
		req := FetchRequest{Receipt: receipt, Config: cfg, Output: filepath.Join(t.TempDir(), "new")}
		fp, e := fetch(t.Context(), req, offline, noCredentials)
		if e != nil {
			t.Fatal(e)
		}
		req.Approval, req.Password = fp.Approval, []byte(password)
		downloaded, e := fetch(t.Context(), req, remote, fakeCredentials)
		if e != nil || downloaded.Status != "verified" {
			t.Fatal(downloaded, e)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if writes != 1 || !stored || complete == abort || abort != removed || deletes > 1 {
		t.Fatal(writes, stored, complete, removed, deletes)
	}
}

func TestS3ResumePaginationAndSessionLock(t *testing.T) {
	dir := t.TempDir()
	binding, e := stateBinding(dir)
	if e != nil {
		t.Fatal(e)
	}
	report := &Report{StateBinding: binding, Approval: strings.Repeat("f", 64)}
	j, e := openJournal(dir, report, []byte(password), true)
	if e != nil {
		t.Fatal(e)
	}
	defer j.close()
	if other, e := openJournal(dir, report, []byte(password), true); e == nil {
		other.close()
		t.Fatal("concurrent writer")
	}
	if j.save(2, "only") != nil || j.save(2, "other") == nil {
		t.Fatal("overwrote an existing upload")
	}
	for _, bad := range []string{"", "digest", "extra", "marker", "id", "size"} {
		calls := 0
		c := webdavClient(route(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls > 2 || r.Method != "GET" || calls == 2 && r.URL.Query().Get("part-number-marker") != "1" {
				t.Fatal("bad page")
			}
			payload := fmt.Sprintf("<ListPartsResult><Bucket>bucket-two</Bucket><Key>cold/one.dr3</Key><UploadId>only</UploadId><IsTruncated>%t</IsTruncated><NextPartNumberMarker>1</NextPartNumberMarker><Part><PartNumber>%d</PartNumber><ETag>\"a\"</ETag><Size>5</Size><ChecksumSHA256>sum</ChecksumSHA256></Part></ListPartsResult>", calls == 1, calls)
			switch bad {
			case "digest":
				payload = strings.Replace(payload, "sum<", "bad<", 1)
			case "extra":
				payload = strings.Replace(payload, "Number>1", "Number>3", 1)
			case "marker":
				payload = strings.Replace(payload, "Marker>1", "Marker>0", 1)
			case "id":
				payload = strings.Replace(payload, "only", "other", 1)
			case "size":
				payload = strings.Replace(payload, "Size>5", "Size>9", 1)
			}
			return s3Response(200, payload), nil
		}))
		m := multipartClient{ctx: t.Context(), client: c, auth: testAuthorization(t)}
		parts := []uploadedSegment{{Number: 1, ChecksumSHA256: "sum"}, {Number: 2, ChecksumSHA256: "sum"}}
		if e = m.resume("only", parts, 10, 5); (e == nil) != (bad == "") {
			t.Fatal(bad, e)
		}
	}
}

func TestS3CancelledMidStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	auth := testAuthorization(t)
	dir := t.TempDir()
	binding, e := stateBinding(dir)
	if e != nil {
		t.Fatal(e)
	}
	j, e := openJournal(dir, &Report{StateBinding: binding, Approval: strings.Repeat("b", 64)}, []byte(password), true)
	if e != nil {
		t.Fatal(e)
	}
	defer j.close()
	c := webdavClient(route(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" && r.URL.RawQuery == "uploads=" {
			return s3Response(200, "<InitiateMultipartUploadResult><Bucket>bucket-two</Bucket><Key>cold/one.dr3</Key><UploadId>paused</UploadId></InitiateMultipartUploadResult>"), nil
		}
		if r.Method != "PUT" {
			t.Fatal("cancellation triggered another operation")
		}
		cancel()
		return nil, ctx.Err()
	}))
	data := bytes.Repeat([]byte("a"), 16384)
	sum := sha256.Sum256(data)
	m := multipartClient{ctx: ctx, client: c, auth: auth}
	if e = m.transfer(j, "", bytes.NewReader(data), storageplan.Part{Number: 2, Bytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}, 5<<20); e == nil {
		t.Fatal("ignored cancellation")
	}
	if id, e := j.load(2); e != nil || id != "paused" {
		t.Fatal("lost resumable state")
	}
}
