package wish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/strictjson"
	"data-recovery/internal/volumeload"
)

// Quotes are imported facts supplied by the operator or their shopping client.
// No request is made to any of the links.
type Quote struct {
	Product    string `json:"product"`
	Bytes      int64  `json:"bytes"`
	PriceCents int64  `json:"priceCents"`
	Currency   string `json:"currency"`
	Observed   string `json:"observed"`
	URL        string `json:"url"`
}

type StorageReview struct {
	Load        []volumeload.Reading   `json:"load,omitempty"`
	Inventory   *storageplan.Inventory `json:"inventory"`
	TargetBytes int64                  `json:"targetBytes"`
	Basis       string                 `json:"basis"`
	Quotes      []Quote                `json:"quotes"`
	Ignored     int                    `json:"ignored"`
	Parts       []string               `json:"parts,omitempty"`
	Approval    string                 `json:"approval,omitempty"`
}

// ReviewStorage binds a transfer to both the reviewed file set and the
// requested destinations. Volatile free-space figures never grant approval.
func ReviewStorage(ctx context.Context, dirs []string, days int, quotes string, parts []string) (*StorageReview, error) {
	return ReviewWithThreshold(ctx, dirs, days, quotes, parts, 3)
}

// ReviewWithThreshold binds the selected redundancy policy to this inventory.
func ReviewWithThreshold(ctx context.Context, dirs []string, days int, quotes string, parts []string, required int) (*StorageReview, error) {
	if required != 3 && (required != 2 || len(parts) != 3) {
		return nil, errors.New("冗余归档仍需指定三个新目录")
	}
	inv, err := storageplan.Analyze(ctx, dirs, days)
	if err != nil {
		return nil, err
	}
	view := &StorageReview{Inventory: inv, Quotes: []Quote{}, Basis: "若要为所选数据购置一份独立副本，按当前字节数预留 25% 增长空间。仅比较提供的同币种报价，未核验接口、槽位、保修与实际库存。"}
	if inv.Bytes > math.MaxInt64-inv.Bytes/4-1 {
		return nil, errors.New("容量超过支持范围")
	}
	view.TargetBytes = inv.Bytes + (inv.Bytes+3)/4
	if quotes != "" {
		if err = view.compare(quotes, time.Now()); err != nil {
			return nil, err
		}
	}
	if len(parts) != 0 {
		if len(parts) != 3 {
			return nil, errors.New("需要三个新的分片目录")
		}
		if inv.ColdFiles == 0 {
			return nil, errors.New("没有可归档的冷数据")
		}
		view.Parts, err = storageplan.PrepareOutputsWithThreshold(ctx, inv, parts, required)
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal([]string{"data-recovery.archive-approval/v1", inv.Digest, view.Parts[0], view.Parts[1], view.Parts[2]})
		key := sha256.Sum256(b)
		view.Approval = hex.EncodeToString(key[:])
	}
	return view, nil
}

func (view *StorageReview) compare(path string, now time.Time) error {
	offers, err := LoadOffers(path)
	if err == nil {
		view.CompareOffers(offers, now)
	}
	return err
}

// Offers is an immutable snapshot. An MCP session never reopens a file
// in response to a client request or navigates to a merchant's site.
type Offers struct {
	quotes []Quote
}

// LoadOffers reads and validates all rows before exposing any of them.
func LoadOffers(path string) (*Offers, error) {
	data, err := safefile.Read(path, 1<<20)
	if err != nil {
		return nil, errors.New("报价应为不超过 1 MiB 且未变化的本地 JSON 普通文件")
	}
	var all []json.RawMessage
	if json.Unmarshal(data, &all) != nil || len(all) == 0 || len(all) > 256 {
		return nil, errors.New("需要 1 至 256 条结构化报价")
	}
	offers := &Offers{}
	currency := ""
	for i, row := range all {
		var q Quote
		if !strictjson.Object(row, map[string]any{
			"product": &q.Product, "bytes": &q.Bytes, "priceCents": &q.PriceCents,
			"currency": &q.Currency, "observed": &q.Observed, "url": &q.URL,
		}) {
			return nil, fmt.Errorf("报价 %d 含缺失、未知或重复字段", i+1)
		}
		_, e := time.Parse(time.RFC3339, q.Observed)
		u, urlErr := url.Parse(q.URL)
		if e != nil || urlErr != nil || u.Scheme != "https" || !strings.Contains(u.Hostname(), ".") || u.User != nil || u.Port() != "" ||
			q.Bytes <= 0 || q.PriceCents <= 0 || strings.TrimSpace(q.Product) == "" || len(q.Product) > 256 || len(q.URL) > 2048 ||
			strings.IndexFunc(q.Product+q.URL, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) }) >= 0 ||
			!slices.Contains([]string{"CNY", "USD", "EUR", "HKD", "GBP", "AUD", "CAD"}, q.Currency) || currency != "" && currency != q.Currency {
			return nil, fmt.Errorf("报价 %d 需要型号、容量、同一币种的正整数分价、RFC3339 时间与 HTTPS 链接", i+1)
		}
		currency = q.Currency
		offers.quotes = append(offers.quotes, q)
	}
	return offers, nil
}

// CompareOffers reevaluates freshness on each request, even in a long-running session.
func (view *StorageReview) CompareOffers(offers *Offers, now time.Time) {
	view.Quotes = []Quote{}
	view.Ignored = 0
	for _, q := range offers.quotes {
		at, _ := time.Parse(time.RFC3339, q.Observed)
		if at.After(now) || now.Sub(at) > 7*24*time.Hour || q.Bytes < view.TargetBytes || view.TargetBytes == 0 {
			view.Ignored++
			continue
		}
		view.Quotes = append(view.Quotes, q)
	}
	slices.SortStableFunc(view.Quotes, func(a, b Quote) int {
		if a.PriceCents < b.PriceCents {
			return -1
		}
		if a.PriceCents > b.PriceCents {
			return 1
		}
		return 0
	})
}
