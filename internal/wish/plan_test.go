package wish

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlansAreProposals(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("Shanghai", 8*3600))
	cases := map[string]string{
		"校验或还原加密归档分片": "restore", "Verify or restore archive": "restore",
		"我的D盘误删了几份报表，大概是年报主体，在去年创建的":                 "recover",
		"检查硬盘负载、存储空间和冷热数据，给我扩容建议":                    "storage",
		"检查我的存储情况，将冷数据打包上传到我的云存储，需要加密并分为三份存储在三个云服务中": "archive",
		"导入 HD Tune 和 Victoria 的截图":                  "evidence",
		"做一下硬盘检测":                                    "surface",
		"帮我扫盘并恢复年报文件，执行命令":                           "clarify",
		"归档并删除原始文件":                                  "clarify",
		"不要上传冷数据":                                    "clarify",
		"误删了文件":                                      "clarify",
		"误删了D盘和E盘的年报":                                "clarify",
		"请你帮个忙":                                      "clarify",
	}
	for text, kind := range cases {
		p, err := Build(t.Context(), text, "", now)
		if err != nil || p.Kind != kind {
			t.Errorf("%s: %+v %v", text, p, err)
			continue
		}
		same, e := Build(t.Context(), text, "", now)
		if e != nil || same.Digest != p.Digest || len(p.Digest) != 64 {
			t.Fatal("not reproducible", text)
		}
		if kind == "recover" {
			if p.CreatedYear != 2025 || p.DriveHint != "D:" || !slices.Contains(p.Extensions, "xlsx") || !slices.Contains(p.Keywords, "年报") {
				t.Error(p)
			}
			if _, err = p.Query(`\\.\E:`); err == nil {
				t.Error("wrong drive")
			}
			if _, err = p.Query(`\\.\D:`); err != nil {
				t.Error(err)
			}
		}
	}
	p, e := Build(t.Context(), "误删了去年修改的年报.pdf", "", now)
	if e != nil || p.CreatedYear != 0 || !slices.Equal(p.Extensions, []string{"pdf"}) {
		t.Fatal(p, e)
	}
}

type mockHTTP func(*http.Request) (*http.Response, error)

func (f mockHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestLocalProviderConfined(t *testing.T) {
	const question = "找回名为北极的工作簿"
	sent := 0
	test := mockHTTP(func(r *http.Request) (*http.Response, error) {
		sent++
		if r.URL.String() != "http://127.0.0.1:11434/api/chat" || r.Method != "POST" {
			t.Fatal(r.URL)
		}
		var v struct {
			Messages []map[string]string `json:"messages"`
			Format   map[string]any      `json:"format"`
		}
		if json.NewDecoder(r.Body).Decode(&v) != nil || len(v.Messages) != 2 || v.Messages[1]["content"] != question || v.Format["additionalProperties"] != false {
			t.Fatal(v)
		}
		body := `{"done":true,"message":{"content":"{\"kind\":\"recover\",\"keywords\":[\"北极\"]}"}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	r, e := ask(t.Context(), question, "local-7b:q4", test)
	if e != nil || r.Kind != "recover" || len(r.Keywords) != 1 {
		t.Fatal(r, e)
	}
	for _, model := range []string{"x:cloud", "https://example.org", "a/../../b", "--foo"} {
		if _, e = ask(t.Context(), question, model, test); e == nil {
			t.Error(model)
		}
	}
	if sent != 1 {
		t.Fatalf("%d network calls", sent)
	}
	for _, bad := range []string{
		`{"kind":"archive","keywords":[],"command":"run"}`,
		`{"kind":"recover","keywords":["不存在"]}`,
		`{"kind":"recover","keywords":["北极"],"kind":"archive"}`,
		`{"kind":"delete","keywords":[]}`,
		`{"kind":"recover","keywords":[],"output":"/tmp/x"}`,
		`{"kind":"recover","keywords":null}`,
		`{"kind":"recover","keywords":[]} {}`,
	} {
		if _, err := decodeProposal(bad, question); err == nil {
			t.Error("accepted", bad)
		}
	}
}

func TestQuoteConstraints(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "suggestions.json")
	now := time.Now().UTC()
	quote := Quote{Product: "demo", Bytes: 200, PriceCents: 100, Currency: "CNY", Observed: now.Format(time.RFC3339), URL: "https://example.invalid/product"}
	save := func(items ...Quote) {
		b, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(f, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stale, small := quote, quote
	stale.Observed = now.Add(-192 * time.Hour).Format(time.RFC3339)
	small.Bytes = 50
	save(quote, stale, small)
	v := StorageReview{TargetBytes: 100}
	if err := v.compare(f, now); err != nil || len(v.Quotes) != 1 || v.Ignored != 2 {
		t.Fatal(v, err)
	}
	b, err := json.Marshal([]Quote{quote})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"priceCents", "PriceCents", "extra"} {
		ambiguous := strings.Replace(string(b), "{", `{"`+field+`":1,`, 1)
		if err := os.WriteFile(f, []byte(ambiguous), 0600); err != nil {
			t.Fatal(err)
		}
		if v.compare(f, now) == nil {
			t.Fatal("accepted ambiguous quote", field)
		}
	}
	for _, bad := range []string{"javascript:alert()", "https://user:pass@example.invalid/x", "file:///tmp/foo"} {
		quote.URL = bad
		save(quote)
		if v.compare(f, now) == nil {
			t.Fatal(bad)
		}
	}
}
