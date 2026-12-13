package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"data-recovery/internal/wish"
)

// Fixed public endpoint, allowlisted marketplaces, explicit type and capacity.
// No local inventories, search prose or file names enter the request.
const marketEndpoint = "https://api.ebay.com/buy/browse/v1/item_summary/search"

// The marketplace header, requested locale, expected currency and permitted
// product links are chosen together. Never take a host from a user or listing.
// https://developer.ebay.com/api-docs/rest-request-components.html
type marketSite struct {
	id, locale, currency, host string
}

var marketSites = map[string]marketSite{
	"US": {"EBAY_US", "en-US", "USD", "www.ebay.com"},
	"UK": {"EBAY_GB", "en-GB", "GBP", "www.ebay.co.uk"},
	"AU": {"EBAY_AU", "en-AU", "AUD", "www.ebay.com.au"},
	"CA": {"EBAY_CA", "en-CA", "CAD", "www.ebay.ca"},
}

var (
	marketSize   = regexp.MustCompile(`(?i)\b([0-9]+(?:\.[0-9]+)?)\s*(TB|GB|PB)\b`)
	marketPrice  = regexp.MustCompile(`^[0-9]{1,8}(?:\.[0-9]{1,2})?$`)
	marketReject = regexp.MustCompile(`(?i)\b(?:case|dock|docking|station|system|workstation|pc|laptop computer|tower|up to|supports?|drive bay|chassis|connector|converter|caddy|enclosure|adapter|housing|tray|lot|pack|bundle|broken|parts|choose|select|each|empty|replacement board|pcb|cover|reader|no drive|cable|warranty only)\b|\b[1-9][0-9]*\s*[x×]\s*[0-9]+\s*(?:TB|GB)|\b[0-9]+\s*[x×]\s+|\b(?:hdd|ssd|tb)\s*[x×]\s*[0-9]+\b|\b[0-9]+\s*[-/]\s*[0-9]+`)
	marketHDD    = regexp.MustCompile(`(?i)\b(?:hdd|hard disk|hard drive)\b`)
	marketSSD    = regexp.MustCompile(`(?i)\b(?:ssd|solid state)\b`)
)

type listing struct {
	Title       string   `json:"title"`
	Link        string   `json:"itemWebUrl"`
	Buying      []string `json:"buyingOptions"`
	Condition   string   `json:"conditionId"`
	Marketplace string   `json:"listingMarketplaceId"`
	Price       struct {
		Value         string `json:"value"`
		Currency      string `json:"currency"`
		ConvertedFrom string `json:"convertedFromCurrency"`
	} `json:"price"`
}

func marketCommand(args []string) (any, error) {
	f := flag.NewFlagSet("market", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.Usage = func() { _, _ = os.Stderr.WriteString("wish market --type hdd|ssd --tb N [--market US|UK|AU|CA]\n") }
	var kind, market string
	var tb int
	invalid := errors.New("请选择 hdd 或 ssd、1–128 的整数 TB 容量和 US、UK、AU 或 CA 市场")
	f.Func("market", "", func(v string) error {
		if _, ok := marketSites[v]; !ok || market != "" {
			return invalid
		}
		market = v
		return nil
	})
	f.Func("type", "", func(v string) error {
		if kind != "" || (v != "hdd" && v != "ssd") {
			return invalid
		}
		kind = v
		return nil
	})
	f.Func("tb", "", func(v string) error {
		n, err := strconv.Atoi(v)
		if tb != 0 || err != nil || n < 1 || n > 128 {
			return invalid
		}
		tb = n
		return nil
	})
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, err
		}
		return nil, invalid
	}
	if f.NArg() != 0 || tb == 0 || kind == "" {
		return nil, invalid
	}
	if market == "" {
		market = "US"
	}
	token := os.Getenv("DR_EBAY_TOKEN")
	if len(token) < 10 || len(token) > 8192 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return nil, errors.New("请通过受保护的环境变量 DR_EBAY_TOKEN 提供 eBay 访问令牌")
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}
	quotes, err := lookupMarket(context.Background(), tr, token, kind, tb, market)
	if err != nil {
		return nil, err
	}
	return quotes, nil
}

func lookupMarket(ctx context.Context, tr http.RoundTripper, token, kind string, tb int, market string) ([]wish.Quote, error) {
	site, ok := marketSites[market]
	if !ok {
		return nil, errors.New("未支持的交易市场")
	}
	q := url.Values{"q": {strconv.Itoa(tb) + "TB " + strings.ToUpper(kind)}, "limit": {"50"}, "filter": {"buyingOptions:{FIXED_PRICE},conditions:{NEW}"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, marketEndpoint+"?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-EBAY-C-MARKETPLACE-ID", site.id)
	req.Header.Set("Accept-Language", site.locale)
	req.Header.Set("Accept", "application/json")
	c := http.Client{Transport: tr, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("访问 eBay 失败，请核对网络连接")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("eBay 返回 HTTP " + strconv.Itoa(resp.StatusCode) + "，请核对应用权限、令牌或调用限额")
	}
	var payload struct {
		Items []listing `json:"itemSummaries"`
	}
	const limit = 2 << 20
	b, e := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if e != nil || len(b) > limit || json.Unmarshal(b, &payload) != nil || len(payload.Items) > 50 {
		return nil, errors.New("无法核实商品查询结果")
	}
	out := []wish.Quote{}
	seen := map[string]bool{}
	when := time.Now().UTC().Format(time.RFC3339)
	for _, v := range payload.Items {
		price, link, ok := v.offer(kind, tb, site)
		if !ok || seen[link] {
			continue
		}
		seen[link] = true
		out = append(out, wish.Quote{Product: v.Title, Bytes: int64(tb) * 1_000_000_000_000, PriceCents: price, Currency: site.currency, Observed: when, URL: link})
	}
	if len(out) == 0 {
		return nil, errors.New("未找到可核对标题、容量和价格的商品，无报价")
	}
	slices.SortStableFunc(out, func(a, b wish.Quote) int {
		if a.PriceCents < b.PriceCents {
			return -1
		}
		if a.PriceCents > b.PriceCents {
			return 1
		}
		return 0
	})
	return out, nil
}

func (v listing) offer(kind string, tb int, site marketSite) (int64, string, bool) {
	if v.Marketplace != "" && v.Marketplace != site.id || v.Price.ConvertedFrom != "" && v.Price.ConvertedFrom != site.currency {
		return 0, "", false
	}
	if v.Condition != "1000" || !slices.Contains(v.Buying, "FIXED_PRICE") || v.Price.Currency != site.currency || !marketPrice.MatchString(v.Price.Value) || len(v.Title) > 256 || len(v.Link) > 2048 ||
		strings.IndexFunc(v.Title, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) }) >= 0 || marketReject.MatchString(v.Title) {
		return 0, "", false
	}
	parts := marketSize.FindAllStringSubmatch(v.Title, -1)
	if len(parts) != 1 || parts[0][1] != strconv.Itoa(tb) || !strings.EqualFold(parts[0][2], "tb") ||
		kind == "hdd" && (!marketHDD.MatchString(v.Title) || marketSSD.MatchString(v.Title)) ||
		kind == "ssd" && (!marketSSD.MatchString(v.Title) || marketHDD.MatchString(v.Title)) {
		return 0, "", false
	}
	u, e := url.Parse(v.Link)
	if e != nil || u.Scheme != "https" || u.Host != site.host || u.User != nil || !strings.HasPrefix(u.Path, "/itm/") || u.RawPath != "" || strings.Contains(u.Path, "..") {
		return 0, "", false
	}
	id := u.Path[strings.LastIndexByte(u.Path, '/')+1:]
	if _, e = strconv.ParseUint(id, 10, 64); e != nil || len(id) < 6 {
		return 0, "", false
	}
	whole, frac, _ := strings.Cut(v.Price.Value, ".")
	cents, e := strconv.ParseInt(whole+(frac + "00")[:2], 10, 64)
	return cents, "https://" + site.host + "/itm/" + id, e == nil && cents > 0
}
