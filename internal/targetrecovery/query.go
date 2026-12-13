package targetrecovery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"data-recovery/internal/types"
	"golang.org/x/text/unicode/norm"
)

// Query contains only positive, literal filters. A user may provide alternative
// names or extensions. Different fields must all match.
type Query struct {
	Keywords    []string `json:"keywords"`
	Extensions  []string `json:"extensions"`
	CreatedYear int      `json:"createdYear"`
	DeletedOnly bool     `json:"deletedOnly"`
}

type Candidate struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	OriginalPath string     `json:"originalPath"`
	Source       string     `json:"source"`
	Size         int64      `json:"size"`
	Extension    string     `json:"extension"`
	CreatedTime  *time.Time `json:"createdTime,omitempty"`
	IsDeleted    *bool      `json:"isDeleted,omitempty"`
	Reasons      []string   `json:"reasons"`
	Missing      []string   `json:"missing"`
}

type Review struct {
	Source           string      `json:"source"`
	ReportPath       string      `json:"reportPath"`
	Fingerprint      string      `json:"fingerprint"`
	ReportSHA256     string      `json:"reportSHA256"`
	Digest           string      `json:"digest"`
	Query            Query       `json:"query"`
	Matches          []Candidate `json:"matches"`
	Alternatives     []Candidate `json:"alternatives"`
	Hints            []Candidate `json:"hints"`
	MatchCount       int         `json:"matchCount"`
	AlternativeCount int         `json:"alternativeCount"`
	HintCount        int         `json:"hintCount"`
	Total            int         `json:"total"`
	SkippedBytes     int64       `json:"skippedBytes"`
	ZeroFilledBytes  int64       `json:"zeroFilledBytes"`
	Warnings         []string    `json:"warnings"`
}

const maxPerGroup = 200

var extensionPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]{0,19}$`)

func fold(s string) string { return strings.ToLower(norm.NFKC.String(s)) }

func terms(input []string, extension bool) ([]string, error) {
	if len(input) > 64 {
		return nil, errors.New("每种文件条件最多 64 项")
	}
	result := make([]string, 0, len(input))
	for _, raw := range input {
		s := fold(strings.TrimSpace(raw))
		if s == "" || !utf8.ValidString(s) || len(s) > 512 || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.ContainsAny(s, "*?/\\") {
			return nil, errors.New("请输入简短的文件名关键词或扩展名，不支持路径和通配符")
		}
		if extension {
			s = strings.TrimPrefix(s, ".")
			if !extensionPattern.MatchString(s) {
				return nil, errors.New("文件扩展名无效")
			}
		}
		result = append(result, s)
	}
	slices.Sort(result)
	return slices.Compact(result), nil
}

func (q Query) normalized() (Query, error) {
	if q.CreatedYear != 0 && (q.CreatedYear < 1601 || q.CreatedYear > 9999) {
		return q, errors.New("创建年份无效")
	}
	if len(q.Keywords) == 0 && len(q.Extensions) == 0 && q.CreatedYear == 0 {
		return q, errors.New("至少指定文件名关键词、扩展名或创建年份之一")
	}
	var err error
	q.Keywords, err = terms(q.Keywords, false)
	if err != nil {
		return q, err
	}
	q.Extensions, err = terms(q.Extensions, true)
	return q, err
}

// Classify known conflicts as exclusions. A missing field never counts as a
// positive match. A generated carving name or a journal deletion timestamp
// cannot establish the original file name or creation year.
func (q Query) classify(f *types.RecoveredFile) (Candidate, bool) {
	c := Candidate{ID: f.ID, Name: f.FileName, OriginalPath: f.OriginalPath, Source: f.Source,
		Size: f.Size, Extension: fold(strings.TrimPrefix(f.Extension, ".")), CreatedTime: f.CreatedTime,
		Reasons: []string{}, Missing: []string{}}
	switch f.Source {
	case "ntfs", "fat", "exfat", "ext", "apfs", "hfsplus", "btrfs", "ntfs-usn-hint":
		c.IsDeleted = &f.IsDeleted
	case "carver":
		c.OriginalPath = ""
		c.CreatedTime = nil
		c.Missing = append(c.Missing, "原文件名", "删除状态")
	default:
		return c, false
	}
	if f.Source == "ntfs-usn-hint" {
		c.CreatedTime = nil
		c.Missing = append(c.Missing, "可读取的数据位置")
	} else if f.Size <= 0 {
		return c, false
	}
	if q.DeletedOnly && c.IsDeleted != nil {
		if !*c.IsDeleted {
			return c, false
		}
		c.Reasons = append(c.Reasons, "已删除")
	}
	// Only a name, type or time match is enough to suggest a candidate.
	matched := false
	if len(q.Extensions) > 0 {
		if c.Extension == "" {
			c.Missing = append(c.Missing, "扩展名")
		} else {
			if !slices.Contains(q.Extensions, c.Extension) {
				return c, false
			}
			matched = true
			c.Reasons = append(c.Reasons, "扩展名 "+c.Extension)
		}
	}
	if len(q.Keywords) > 0 && f.Source != "carver" {
		base := strings.TrimSuffix(f.FileName, filepath.Ext(f.FileName))
		if base == "" {
			c.Missing = append(c.Missing, "原文件名")
		} else {
			name := fold(base)
			i := slices.IndexFunc(q.Keywords, func(word string) bool { return strings.Contains(name, word) })
			if i < 0 {
				return c, false
			}
			matched = true
			c.Reasons = append(c.Reasons, "文件名包含 "+q.Keywords[i])
		}
	}
	if q.CreatedYear != 0 {
		if c.CreatedTime == nil || c.CreatedTime.IsZero() {
			c.CreatedTime = nil
			c.Missing = append(c.Missing, "创建时间")
		} else {
			if c.CreatedTime.Year() != q.CreatedYear {
				return c, false
			}
			matched = true
			c.Reasons = append(c.Reasons, fmt.Sprintf("创建年份 %d", q.CreatedYear))
		}
	}
	return c, matched
}

// Find is offline. It does not access the source listed inside the report.
func Find(ctx context.Context, reportPath string, q Query) (*Review, error) {
	review, _, err := reviewReport(ctx, reportPath, q)
	return review, err
}

func reviewReport(ctx context.Context, reportPath string, q Query) (*Review, *dataset, error) {
	q, err := q.normalized()
	if err != nil {
		return nil, nil, err
	}
	reportPath, err = filepath.Abs(reportPath)
	if err != nil {
		return nil, nil, err
	}
	d, err := load(ctx, reportPath)
	if err != nil {
		return nil, nil, err
	}
	r := &Review{Source: d.snapshot.DrivePath, ReportPath: reportPath, Fingerprint: d.snapshot.SourceFingerprint,
		ReportSHA256: d.sha, Query: q, Total: len(d.snapshot.Files), SkippedBytes: d.skipped, ZeroFilledBytes: d.filled,
		Matches: []Candidate{}, Alternatives: []Candidate{}, Hints: []Candidate{}, Warnings: []string{}}
	// Reserve the first places for candidates with stronger metadata. Weak
	// signature-only matches must not crowd out filename matches.
	var carvings []Candidate
	for _, file := range d.snapshot.Files {
		if e := ctx.Err(); e != nil {
			return nil, nil, e
		}
		c, ok := q.classify(file)
		if !ok {
			continue
		}
		switch {
		case file.Source == "ntfs-usn-hint":
			r.HintCount++
			if len(r.Hints) < maxPerGroup {
				r.Hints = append(r.Hints, c)
			}
		case len(c.Missing) == 0:
			r.MatchCount++
			if len(r.Matches) < maxPerGroup {
				r.Matches = append(r.Matches, c)
			}
		default:
			r.AlternativeCount++
			if file.Source == "carver" {
				if len(carvings) < maxPerGroup {
					carvings = append(carvings, c)
				}
			} else if len(r.Alternatives) < maxPerGroup {
				r.Alternatives = append(r.Alternatives, c)
			}
		}
	}
	r.Alternatives = append(r.Alternatives, carvings[:min(len(carvings), maxPerGroup-len(r.Alternatives))]...)
	if d.skipped > 0 || d.filled > 0 || d.snapshot.Mode != "full" {
		r.Warnings = append(r.Warnings, "扫描模式或读取缺口可能影响候选范围，请核对原始扫描报告。")
	}
	if r.AlternativeCount > 0 {
		r.Warnings = append(r.Warnings, "备选文件缺少部分元数据。按签名识别的文件无法证明原名或删除状态。")
	}
	if r.HintCount > 0 {
		r.Warnings = append(r.Warnings, "USN 删除记录仅供查证，缺少对应的数据位置，不能直接恢复。")
	}
	if max(r.MatchCount, r.AlternativeCount, r.HintCount) > maxPerGroup {
		r.Warnings = append(r.Warnings, "每组最多展示 200 项。请缩小搜索条件后核对其余候选。")
	}
	r.Digest, err = r.digest()
	if err != nil {
		return nil, nil, err
	}
	return r, d, nil
}

// ValidDigest checks whether the displayed review still matches the digest.
// Authorization must additionally compare an independently supplied value and
// recompute candidates from the original report in Recover.
func (r *Review) ValidDigest() bool {
	if r == nil || r.Digest == "" {
		return false
	}
	got, err := r.digest()
	return err == nil && got == r.Digest
}

func (r Review) digest() (string, error) {
	r.Digest = ""
	h := sha256.New()
	// Include the original report hash, normalized filters, candidate groups
	// and displayed evidence. Never alter the caller's copy.
	if err := json.NewEncoder(h).Encode(r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
