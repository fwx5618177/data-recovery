package targetrecovery

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"data-recovery/internal/recovery"
	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

const (
	MaxContentIDs   = 32
	MaxContentTerms = 8
	maxBodySize     = 8 << 20
	maxBodies       = 64 << 20
	maxExpanded     = 128 << 20
)

// ContentReview is independent of the original candidate list. Its digest
// identifies the reviewed selection scope, never a new recovery permission.
type ContentReview struct {
	Digest      string          `json:"digest"`
	Terms       []string        `json:"terms"`
	Results     []ContentResult `json:"results"`
	Matched     int             `json:"matched"`
	Unknown     int             `json:"unknown"`
	Unsupported int             `json:"unsupported"`
}

type ContentResult struct {
	ID           string   `json:"id"`
	Method       string   `json:"method,omitempty"`
	Status       string   `json:"status"`
	MatchedTerms []string `json:"matchedTerms"`
	Reason       string   `json:"reason"`
}

type ContentOptions struct {
	OCR bool `json:"ocr"`
}

// The decoder retains only a bit per requested term for each text unit.
// Matches can join adjacent formatting runs, never unrelated cells or paragraphs.
type contentTerms []string

func (terms contentTerms) hits(text string) uint8 {
	text = fold(text)
	var mask uint8
	for i, term := range terms {
		if strings.Contains(text, term) {
			mask |= 1 << i
		}
	}
	return mask
}

func normalizedContentTerms(input []string) (contentTerms, error) {
	if len(input) == 0 || len(input) > MaxContentTerms {
		return nil, errors.New("请指定 1 至 8 个正文关键词")
	}
	keys := make(contentTerms, 0, len(input))
	for _, k := range input {
		if !utf8.ValidString(k) || len(k) > 256 || strings.TrimSpace(k) != k || strings.IndexFunc(k, unicode.IsControl) >= 0 {
			return nil, errors.New("正文关键词不能包含控制字符或首尾空格")
		}
		key := fold(k)
		if key == "" || utf8.RuneCountInString(key) > 64 || slices.Contains(keys, key) {
			return nil, errors.New("正文关键词须为不重复的 1 至 64 个字符")
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// SearchContent reuses the checked source and recovery index. The preview
// reader writes only into a bounded buffer. No document application runs.
func SearchContent(ctx context.Context, reportPath string, q Query, source, digest string, ids, terms []string) (*ContentReview, error) {
	return SearchContentWithOptions(ctx, reportPath, q, source, digest, ids, terms, ContentOptions{})
}

// SearchContentWithOptions requires separate opt-in before decoding images or
// rendering image-only PDF pages. Existing callers perform text extraction only.
func SearchContentWithOptions(ctx context.Context, reportPath string, q Query, source, digest string, ids, terms []string, opts ContentOptions) (*ContentReview, error) {
	if len(ids) == 0 || len(ids) > MaxContentIDs || !q.DeletedOnly {
		return nil, errors.New("请明确选择 1 至 32 个误删候选 ID")
	}
	keys, err := normalizedContentTerms(terms)
	if err != nil {
		return nil, err
	}
	_, selected, snap, err := selectReviewed(ctx, reportPath, q, source, digest, ids)
	if err != nil {
		return nil, err
	}
	engine := recovery.NewEngine()
	defer engine.Shutdown()
	if err = engine.RestoreSelection(ctx, snap); err != nil {
		return nil, err
	}
	out := &ContentReview{Digest: digest, Terms: slices.Clone(terms)}
	budget := contentBudget{read: maxBodies, expanded: maxExpanded, ocr: opts.OCR, helperTime: 30 * time.Second}
	for _, c := range selected {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		item := budget.inspect(ctx, c, keys, terms, engine.ReadFilePreview)
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		switch item.Status {
		case "matched":
			out.Matched++
		case "unknown":
			out.Unknown++
		case "unsupported":
			out.Unsupported++
		}
		out.Results = append(out.Results, item)
	}
	slices.SortStableFunc(out.Results, func(a, b ContentResult) int {
		return len(b.MatchedTerms) - len(a.MatchedTerms)
	})
	return out, nil
}

type contentBudget struct {
	read, expanded int64
	ocr            bool
	helperTime     time.Duration
}

func (b *contentBudget) inspect(ctx context.Context, c Candidate, keys contentTerms, terms []string, preview func(string, int) ([]byte, error)) ContentResult {
	result := ContentResult{ID: c.ID, Status: "unknown", MatchedTerms: []string{}}
	switch c.Extension {
	case "txt", "csv":
		result.Method = "text"
	case "docx", "xlsx", "pptx":
		result.Method = "office"
	case "doc", "xls", "ppt":
		result.Method = "legacy"
	case "pdf":
		result.Method = "pdf"
	case "jpg", "jpeg", "png":
		if !b.ocr {
			result.Status, result.Reason = "unsupported", "图片复核须明确开启本机 OCR"
			return result
		}
		result.Method = "ocr"
	default:
		result.Status, result.Reason = "unsupported", "不支持该文件类型"
		return result
	}
	if c.Size <= 0 || c.Size > maxBodySize || c.Size > b.read {
		result.Reason = "超出单文件或本次累计读取限额"
		return result
	}
	b.read -= c.Size
	raw, err := preview(c.ID, int(c.Size))
	defer clear(raw)
	if err != nil || int64(len(raw)) != c.Size || ctx.Err() != nil {
		result.Reason = "无法完整读取候选数据"
		return result
	}
	var mask uint8
	switch result.Method {
	case "text":
		text, ok := decodeBody(raw)
		if !ok {
			result.Reason = "文本为空、含二进制数据或编码无法确认"
			return result
		}
		mask = keys.hits(text)
	case "office":
		var ok bool
		mask, ok = officeText(ctx, c.Extension, raw, keys, &b.expanded)
		if !ok {
			result.Reason = "正文不可验证、为空、已加密或超过解析限额"
			return result
		}
	case "legacy":
		var ok bool
		mask, ok = legacyText(ctx, c.Extension, raw, keys)
		if !ok {
			result.Reason = "旧版文档缺少可核实正文、结构不支持、已加密或损坏"
			return result
		}
	case "pdf", "ocr":
		var reason string
		mask, result.Method, reason = b.searchDocument(ctx, result.Method, raw, keys)
		if reason != "" {
			result.Reason = reason
			return result
		}
	}
	for i, term := range terms {
		if mask&(1<<i) != 0 {
			result.MatchedTerms = append(result.MatchedTerms, term)
		}
	}
	if len(result.MatchedTerms) > 0 {
		result.Status, result.Reason = "matched", "可提取正文中存在所列关键词"
	} else {
		result.Status, result.Reason = "not_found", "在支持提取的正文范围内未命中"
	}
	if result.Method == "ocr" || result.Method == "pdf-ocr" {
		result.Reason += "。包含 OCR 识别结果，可能误识或漏识，请人工核对"
	}
	return result
}

func decodeBody(raw []byte) (string, bool) {
	var err error
	switch {
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}), bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		raw, err = textunicode.UTF16(textunicode.LittleEndian, textunicode.ExpectBOM).NewDecoder().Bytes(raw)
	case bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf}):
		raw = raw[3:]
	case !utf8.Valid(raw):
		decoded, e := simplifiedchinese.GBK.NewDecoder().Bytes(raw)
		if e != nil {
			return "", false
		}
		encoded, e := simplifiedchinese.GBK.NewEncoder().Bytes(decoded)
		if e != nil || !bytes.Equal(encoded, raw) {
			return "", false
		}
		raw = decoded
	}
	// Some sector-aligned records have zero padding after their last byte.
	raw = bytes.TrimRight(raw, "\x00")
	if err != nil || !utf8.Valid(raw) || len(bytes.TrimSpace(raw)) == 0 || bytes.IndexFunc(raw, func(r rune) bool {
		return r == utf8.RuneError || unicode.IsControl(r) && r != '\t' && r != '\r' && r != '\n' && r != '\f'
	}) >= 0 {
		return "", false
	}
	return string(raw), true
}
