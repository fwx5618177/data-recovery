package cloudpublish

import (
	"bytes"
	"crypto/sha256"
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
	"time"
)

// Public example values from Amazon S3's header-based SigV4 test vectors,
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html
// Both signatures and the extra conditional PUT case were independently
// checked offline using the AWS CLI's botocore.auth.S3SigV4Auth.
func TestS3SigV4Examples(t *testing.T) {
	now := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		method, host, path, body, region, access, session, signed, signature string
		extra                                                                map[string]string
	}{
		{"GET", "examplebucket.s3.amazonaws.com", "/test.txt", "", "us-east-1", "AKIAIOSFODNN7EXAMPLE", "",
			"host;range;x-amz-content-sha256;x-amz-date",
			"f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41",
			map[string]string{"Range": "bytes=0-9"}},
		{"PUT", "examplebucket.s3.amazonaws.com", "/test%24file.text", "Welcome to Amazon S3.", "us-east-1", "AKIAIOSFODNN7EXAMPLE", "",
			"date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class",
			"98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"}},
		{"PUT", "sample-archive.s3.us-west-2.amazonaws.com", "/cold/volume_01~.dr3", "synthetic part", "us-west-2", "ASIAIOSFODNN7EXAMPLE", "SYNTHETIC+TOKEN/01==",
			"content-type;host;if-none-match;x-amz-content-sha256;x-amz-date;x-amz-security-token",
			"c075101a368f5a673c87dfc8279ad418028f8d37741da0fcb88cc92fd63e626e",
			map[string]string{"Content-Type": "application/octet-stream", "If-None-Match": "*"}},
	} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, "https://"+tc.host+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range tc.extra {
			req.Header.Set(k, v)
		}
		client := awsCredentials{access: tc.access, secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", session: tc.session, region: tc.region}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(tc.body)))
		client.sign(req, digest, now)
		want := "AWS4-HMAC-SHA256 Credential=" + tc.access + "/20130524/" + tc.region + "/s3/aws4_request, SignedHeaders=" + tc.signed + ", Signature=" + tc.signature
		if req.Header.Get("Authorization") != want || req.Header.Get("X-Amz-Security-Token") != tc.session || req.Header.Get("X-Amz-Content-Sha256") != digest {
			t.Fatalf("%s %s differs from the reference signature", tc.method, tc.path)
		}
	}
}

const mixedConfig = `{"targets":[
  {"url":"https://one.example/cold/","authEnv":"DR_DAV_ONE","createOnly":true},
  {"protocol":"s3","url":"https://bucket-two.s3.us-west-2.amazonaws.com/cold/","accessKeyEnv":"DR_S3_B_ACCESS","secretKeyEnv":"DR_S3_B_SECRET","createOnly":true},
  {"protocol":"s3","url":"https://bucket-three.s3.eu-west-1.amazonaws.com/","accessKeyEnv":"DR_S3_C_ACCESS","secretKeyEnv":"DR_S3_C_SECRET","sessionTokenEnv":"DR_S3_C_SESSION","createOnly":true}
]}`

func fakeCredentials(key string) string {
	return map[string]string{
		"DR_DAV_ONE": "Bearer local-demo", "DR_S3_B_ACCESS": "AKIA" + strings.Repeat("B", 16),
		"DR_S3_B_SECRET": strings.Repeat("b", 40), "DR_S3_C_ACCESS": "ASIA" + strings.Repeat("C", 16),
		"DR_S3_C_SECRET": strings.Repeat("c", 40), "DR_S3_C_SESSION": "fixture+session/value==",
	}[key]
}

func TestS3MixedPublishFetchOffline(t *testing.T) {
	parts, config, local := fixture(t)
	write(t, config, []byte(mixedConfig))
	targets, err := loadTargets(config)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := Run(t.Context(), parts, config, []byte(password), "")
	if err != nil || preview.Parts[0].Protocol != "" || preview.Parts[1].Protocol != "s3" || preview.Parts[2].Protocol != "s3" {
		t.Fatal(preview, err)
	}
	var mu sync.Mutex
	stored := map[string][]byte{}
	puts := 0
	remote := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		number := -1
		for i, target := range targets {
			if target.URL+preview.Parts[i].Name == "https://"+r.Host+r.URL.RequestURI() {
				number = i
			}
		}
		if number < 0 {
			t.Error("unexpected destination")
			w.WriteHeader(403)
			return
		}
		target := targets[number]
		auth := r.Header.Get("Authorization")
		if target.S3 == nil {
			if auth != fakeCredentials(target.AuthEnv) || r.Header.Get("X-Amz-Date") != "" || r.Header.Get("X-Amz-Security-Token") != "" {
				t.Error("wrong credential type")
			}
		} else {
			cfg := target.S3
			if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential="+fakeCredentials(cfg.AccessKeyEnv)+"/") ||
				!strings.Contains(auth, "/"+cfg.Region+"/s3/aws4_request, ") || strings.Contains(auth, fakeCredentials(cfg.SecretKeyEnv)) ||
				r.Header.Get("X-Amz-Security-Token") != fakeCredentials(cfg.SessionTokenEnv) {
				t.Error("wrong S3 credentials or region")
			}
			bodyHash := fmt.Sprintf("%x", sha256.Sum256(nil))
			if r.Method == "PUT" {
				bodyHash = local.Parts[number].SHA256
				if !strings.Contains(auth, ";if-none-match;") {
					t.Error("missing signed conditional header")
				}
			}
			if r.Header.Get("X-Amz-Content-Sha256") != bodyHash {
				t.Error("incorrect S3 payload hash")
			}
		}
		switch r.Method {
		case "GET":
			b, ok := stored[r.Host]
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(b)
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" || stored[r.Host] != nil {
				t.Error("overwrite")
				w.WriteHeader(412)
				return
			}
			b, e := io.ReadAll(r.Body)
			if e != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != local.Parts[number].SHA256 {
				t.Error("unexpected object payload")
			}
			stored[r.Host] = b
			puts++
			if target.S3 != nil {
				w.WriteHeader(200)
			} else {
				w.WriteHeader(201)
			}
		default:
			t.Error("wrong method")
		}
	})
	report, err := run(t.Context(), parts, config, []byte(password), preview.Approval, remote, fakeCredentials)
	if err != nil || report.Status != "verified" {
		t.Fatal(report, err)
	}
	b, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DR_S3_B_ACCESS", "DR_S3_B_SECRET", "DR_S3_C_SESSION", "DR_DAV_ONE"} {
		if bytes.Contains(b, []byte(key)) || bytes.Contains(b, []byte(fakeCredentials(key))) {
			t.Error("credential leak in report")
		}
	}
	req := FetchRequest{Config: config, Receipt: filepath.Join(filepath.Dir(config), "receipt.json"), Output: filepath.Join(filepath.Dir(config), "download")}
	write(t, req.Receipt, b)
	plan, err := Fetch(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.Approval, req.Password = plan.Approval, []byte(password)
	fetched, err := fetch(t.Context(), req, remote, fakeCredentials)
	if err != nil || fetched.Status != "verified" {
		t.Fatal(fetched, err)
	}
	for i, p := range local.Parts {
		got, err := os.ReadFile(filepath.Join(req.Output, fmt.Sprintf("part-%d", i+1), "archive.dr3"))
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(got)) != p.SHA256 {
			t.Error("download did not match local ciphertext")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 3 {
		t.Fatal("unexpected write count")
	}
}

func TestS3RestrictionsAndCredentialIsolation(t *testing.T) {
	for _, pair := range [][2]string{
		{"bucket-two.s3.us-west-2.amazonaws.com", "bucket-two.s3.us-west-2.amazonaws.com.invalid"},
		{"bucket-two.s3.us-west-2.amazonaws.com", "bucket-two.s3.amazonaws.com"},
		{"bucket-two", "bucket-three"}, {"bucket-two", "bad.dotted"}, {"bucket-two", "bad--x-s3"},
		{"bucket-two", "xn--bucket"}, {"us-west-2", "not-a-1"}, {"us-west-2", "cn-north-1"},
		{"DR_S3_B_ACCESS", "AWS_ACCESS_KEY_ID"}, {"DR_S3_B_ACCESS", "DR_DAV_ONE"},
		{"DR_S3_B_ACCESS", "DR_S3_B_SECRET"}, {"DR_S3_B_SECRET", "DR_S3_C_SESSION"},
		{`"protocol":"s3"`, `"protocol":"other"`}, {`"protocol":"s3"`, `"protocol":"s3","protocol":"s3"`},
		{`"accessKeyEnv"`, `"authEnv":"DR_DAV_TWO","accessKeyEnv"`},
		{"DR_S3_C_SESSION", ""}, {"DR_S3_C_SESSION", "DR_S3_B_SECRET"},
		{"us-west-2.amazonaws.com/cold/", "us-west-2.amazonaws.com/" + strings.Repeat("a", 995) + "/"},
	} {
		if _, err := parseTargets([]byte(strings.Replace(mixedConfig, pair[0], pair[1], 1))); err == nil {
			t.Fatal("accepted unsafe target", pair)
		}
	}
	targets, err := parseTargets([]byte(mixedConfig))
	if err != nil {
		t.Fatal(err)
	}
	items := []Object{{Number: 1, Name: "1"}, {Number: 2, Name: "2"}, {Number: 3, Name: "3"}}
	for _, pair := range [][2]string{
		{"DR_S3_C_SESSION", ""}, {"DR_S3_C_SESSION", "unsafe\r\nheader"}, {"DR_S3_C_SECRET", fakeCredentials("DR_S3_B_SECRET")},
		{"DR_S3_B_ACCESS", "ASIA" + strings.Repeat("B", 16)}, {"DR_S3_B_SECRET", "short"}, {"DR_S3_C_ACCESS", fakeCredentials("DR_S3_B_ACCESS")},
	} {
		_, err := credentials(items, targets, func(name string) string {
			if name == pair[0] {
				return pair[1]
			}
			return fakeCredentials(name)
		})
		if !errors.Is(err, errCredentials) {
			t.Error("unsafe credential accepted")
		}
	}
	auth, err := credentials(items, targets, fakeCredentials)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", auth[0].endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	if auth[1].apply(req, "") == nil || req.Header.Get("Authorization") != "" {
		t.Fatal("signed for wrong destination")
	}
	req, err = http.NewRequestWithContext(t.Context(), "PUT", auth[1].endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("If-None-Match", "*")
	req.ContentLength = s3Limit + 1
	if !errors.Is(auth[1].apply(req, strings.Repeat("0", 64)), errS3Size) {
		t.Fatal("oversize upload accepted")
	}
}

func TestS3WebDAVApprovalCompatibility(t *testing.T) {
	targets, err := parseTargets([]byte(configJSON))
	if err != nil {
		t.Fatal(err)
	}
	r := Report{ArchiveID: strings.Repeat("1", 32), ArchiveSHA256: strings.Repeat("2", 64), RequiredParts: 3, Status: "verified"}
	for i, tgt := range targets {
		name := fmt.Sprintf("%s-part-%d.dr3", r.ArchiveID, i+1)
		r.Parts = append(r.Parts, Object{Number: i + 1, Host: tgt.Host, Name: name, TargetSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(tgt.URL+name))),
			Bytes: int64(101 + i), SHA256: strings.Repeat(fmt.Sprint(i+1), 64), Status: "verified"})
	}
	// Frozen output of the WebDAV-only v2 schema before adding S3.
	r.Approval = "e7c7343cdafb6e4fc56a6abbf9ca51eb8f8456e3188ecd8c9db30dd8c0e1efb4"
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeReceipt(b, targets); err != nil {
		t.Fatal("old WebDAV approval changed", err)
	}
}

func TestS3FailsClosedOnDenialAndConditionalConflict(t *testing.T) {
	_, _, local := fixture(t)
	targets, err := parseTargets([]byte(mixedConfig))
	if err != nil {
		t.Fatal(err)
	}
	p := local.Parts[1]
	auth, err := credentials([]Object{{Number: 2, Name: "test.dr3"}}, targets, fakeCredentials)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{403, 301, 412, 409, 201} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var mu sync.Mutex
			reads, writes := 0, 0
			rt := fakeDAV(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == "GET" {
					reads++
					switch code {
					case 403:
						w.WriteHeader(http.StatusForbidden)
					case 301:
						http.Redirect(w, r, "https://other.example/", http.StatusMovedPermanently)
					default:
						w.WriteHeader(http.StatusNotFound)
					}
					return
				}
				writes++
				if r.Method != "PUT" || r.Header.Get("If-None-Match") != "*" {
					t.Error("unsafe write")
				}
				w.WriteHeader(code)
			})
			status, err := upload(t.Context(), webdavClient(rt), p, auth[0].endpoint, auth[0])
			mu.Lock()
			defer mu.Unlock()
			denied := code == 403 || code == 301
			if err == nil || reads != 1 || (denied && (writes != 0 || status != "blocked")) || (!denied && (writes != 1 || status != "unverified")) {
				t.Fatal(status, err, reads, writes)
			}
		})
	}
}
