package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type marketMock func(*http.Request) (*http.Response, error)

func (f marketMock) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestMarketDoesNotForwardTokensOrAcceptUnclearCapacity(t *testing.T) {
	const product = `{"title":"New 8TB HDD","conditionId":"1000","buyingOptions":["FIXED_PRICE"],"price":{"currency":"USD","value":"112.90"},"itemWebUrl":"https://www.ebay.com/itm/123456789"}`
	list := []string{product, product}
	for _, v := range []string{"New 8TB HDD enclosure", "New 8TB SSD", "8TB HDD 4TB", "4.8TB HDD", "2x 8TB HDD", "8TB HDD lot", "2-8TB HDD"} {
		list = append(list, strings.Replace(product, "New 8TB HDD", v, 1))
	}
	list = append(list, strings.Replace(product, "www.ebay.com", "fake.invalid", 1))
	calls := 0
	mock := marketMock(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.ebay.com" || r.URL.Query().Get("q") != "8TB HDD" || len(r.URL.Query()) != 3 || r.Header.Get("Authorization") != "Bearer demo" || r.Body != nil {
			t.Fatal("unexpected request")
		}
		h := http.Header{}
		code := 200
		if calls > 1 {
			h.Set("Location", "https://fake.invalid/")
			code = 302
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(`{"itemSummaries":[` + strings.Join(list, ",") + "]}"))}, nil
	})
	quotes, e := lookupMarket(t.Context(), mock, "demo", "hdd", 8, "US")
	if e != nil || len(quotes) != 1 || quotes[0].PriceCents != 11290 {
		t.Fatal(quotes, e)
	}
	if _, e = lookupMarket(t.Context(), mock, "demo", "hdd", 8, "US"); e == nil || calls != 2 {
		t.Fatal("redirect was followed")
	}
}

func TestOfferAmbiguousProducts(t *testing.T) {
	item := listing{Buying: []string{"FIXED_PRICE"}, Condition: "1000", Link: "https://www.ebay.com/itm/123456789?tracking=1"}
	item.Price.Value, item.Price.Currency = "149.99", "USD"
	for _, v := range []string{"8TB HDD docking station", "PC workstation 8TB HDD", "Up to 8TB HDD support", "8TB SSD drive bay only", "8TB HDD/SSD", "8TB HDD enclosure", "8TB HDD 4TB", "4.8TB HDD", "2x 8TB HDD", "8TB HDD lot", "2-8TB HDD"} {
		item.Title = v
		for _, k := range []string{"hdd", "ssd"} {
			if _, _, ok := item.offer(k, 8, marketSites["US"]); ok {
				t.Error("unexpected listing", v)
			}
		}
	}
	item.Title = "8TB SSD PCIe 4.0 x4 NVMe"
	if _, link, ok := item.offer("ssd", 8, marketSites["US"]); !ok || link != "https://www.ebay.com/itm/123456789" {
		t.Fatal("incorrect SSD link", link)
	}
}

func TestMarketEnforcesOneLocaleAndCurrency(t *testing.T) {
	for _, tc := range []struct{ code, id, lang, currency, host string }{
		{"US", "EBAY_US", "en-US", "USD", "www.ebay.com"},
		{"UK", "EBAY_GB", "en-GB", "GBP", "www.ebay.co.uk"},
		{"CA", "EBAY_CA", "en-CA", "CAD", "www.ebay.ca"},
		{"AU", "EBAY_AU", "en-AU", "AUD", "www.ebay.com.au"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			origin := "https://" + tc.host + "/itm/"
			v := listing{Title: "New 4TB SSD", Condition: "1000", Buying: []string{"FIXED_PRICE"}, Link: origin + "125659878?tracking=private", Marketplace: tc.id}
			v.Price.Currency, v.Price.Value = tc.currency, "100.2"
			mix := v
			mix.Price.Currency = "HKD"
			mix.Link = origin + "135425767"
			bad := v
			bad.Marketplace = "EBAY_HK"
			bad.Link = origin + "888888"
			converted := v
			converted.Price.ConvertedFrom = "JPY"
			converted.Link = origin + "777777"
			list := []listing{bad, mix, converted, v}
			for _, target := range []string{"www.ebay.com.hk", tc.host + ".invalid", tc.host + ":80", "user@" + tc.host, tc.host + "@example.org"} {
				wrong := v
				wrong.Link = "https://" + target + "/itm/999999"
				list = append(list, wrong)
			}
			data, err := json.Marshal(map[string]any{"itemSummaries": list})
			if err != nil {
				t.Fatal(err)
			}
			mock := marketMock(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("X-EBAY-C-MARKETPLACE-ID") != tc.id || req.Header.Get("Accept-Language") != tc.lang || req.URL.Host != "api.ebay.com" {
					t.Fatal("invalid locale or host")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
			})
			q, err := lookupMarket(t.Context(), mock, "demo", "ssd", 4, tc.code)
			if err != nil || len(q) != 1 || q[0].PriceCents != 10020 || q[0].Currency != tc.currency || q[0].URL != origin+"125659878" {
				t.Fatal(q, err)
			}
		})
	}
}

func TestMarketValidationBeforeNetwork(t *testing.T) {
	t.Setenv("DR_EBAY_TOKEN", "")
	const bad = "US、UK、AU 或 CA"
	for _, extra := range [][]string{{"--market", "GB"}, {"--market", "CA", "--market", "UK"}, {"--market", ""}, {"--market", "https://fake.invalid"}} {
		args := append([]string{"--tb", "4", "--type", "hdd"}, extra...)
		if _, e := marketCommand(args); e == nil || !strings.Contains(e.Error(), bad) {
			t.Fatal(args, e)
		}
	}
	if _, err := lookupMarket(t.Context(), marketMock(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil }), "demo", "ssd", 4, "invalid"); err == nil {
		t.Fatal("unsupported market")
	}
}
