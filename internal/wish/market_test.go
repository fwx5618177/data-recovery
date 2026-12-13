package wish

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMarketQuotesMustShareCurrency(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quotes.json")
	write := func(items ...Quote) error {
		data, err := json.Marshal(items)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		_, err = LoadOffers(path)
		return err
	}
	original := Quote{Product: "demo", Bytes: 4_000_000_000_000, PriceCents: 11600, Currency: "USD", Observed: time.Now().UTC().Format(time.RFC3339), URL: "https://example.invalid/offer"}
	for _, unit := range []string{"GBP", "AUD", "CAD"} {
		other := original
		other.Currency = unit
		if err := write(other); err != nil {
			t.Fatal(unit, err)
		}
		if err := write(original, other); err == nil {
			t.Fatal("direct comparison of USD and " + unit)
		}
	}
}
