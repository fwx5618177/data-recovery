//go:build cgo

package updater

import (
	"errors"
	"net/http"
	"net/url"
	"testing"

	"golang.org/x/net/http/httpproxy"
)

func TestMacUpdateProxy(t *testing.T) {
	req, _ := http.NewRequest(http.MethodGet, "https://github.com/owner/repo", nil)
	for _, tc := range []struct {
		env, except, system, want string
		failed                    bool
	}{
		{"", "", "http://127.0.0.1:7890", "http://127.0.0.1:7890", false},
		{"", "", "socks5://[::1]:1080", "socks5://[::1]:1080", false},
		{"http://localhost:8888", "", "error", "http://localhost:8888", false},
		{"", "github.com", "http://127.0.0.1:7890", "", false},
		{"", "", "", "", false},
		{"", "", "error", "", true},
	} {
		conf := &httpproxy.Config{HTTPSProxy: tc.env, NoProxy: tc.except}
		u, err := resolveMacProxy(req, conf, func(*url.URL) (string, error) {
			if tc.system == "error" {
				return "", errors.New("proxy unavailable")
			}
			return tc.system, nil
		})
		var got string
		if u != nil {
			got = u.String()
		}
		if (err != nil) != tc.failed || got != tc.want {
			t.Errorf("%+v got %q %v", tc, got, err)
		}
	}
	if (Client{Product: "desktop"}).httpTransport() == http.DefaultTransport {
		t.Fatal("must use dedicated update transport")
	}
}
