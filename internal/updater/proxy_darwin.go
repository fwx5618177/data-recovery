//go:build cgo

package updater

/*
#cgo LDFLAGS: -framework CoreFoundation -framework CFNetwork
#include <CoreFoundation/CoreFoundation.h>
#include <CFNetwork/CFNetwork.h>
#include <stdlib.h>
#include <string.h>

// Resolve the first route exactly as configured. Never execute PAC JavaScript
// here or silently fall back to a direct connection on a proxy failure.
static int macProxy(const char *origin, char *host, int cap, int *port) {
    CFURLRef url = CFURLCreateWithBytes(NULL, (const UInt8 *)origin, strlen(origin), kCFStringEncodingUTF8, NULL);
    if (!url) return -1;
    CFDictionaryRef settings = CFNetworkCopySystemProxySettings();
    CFArrayRef routes = settings ? CFNetworkCopyProxiesForURL(url, settings) : NULL;
    if (settings) CFRelease(settings);
    CFRelease(url);
    if (!routes) return -1;
    int kind = -1;
    if (CFArrayGetCount(routes) > 0) {
        CFDictionaryRef entry = CFArrayGetValueAtIndex(routes, 0);
        CFStringRef type = CFDictionaryGetValue(entry, kCFProxyTypeKey);
        if (type && CFEqual(type, kCFProxyTypeNone)) {
            kind = 0;
        } else if (type && (CFEqual(type, kCFProxyTypeHTTP) || CFEqual(type, kCFProxyTypeHTTPS) || CFEqual(type, kCFProxyTypeSOCKS))) {
            CFStringRef name = CFDictionaryGetValue(entry, kCFProxyHostNameKey);
            CFNumberRef number = CFDictionaryGetValue(entry, kCFProxyPortNumberKey);
            if (name && number && CFStringGetCString(name, host, cap, kCFStringEncodingUTF8)
                    && CFNumberGetValue(number, kCFNumberIntType, port))
                kind = CFEqual(type, kCFProxyTypeSOCKS) ? 2 : 1;
        } else if (type && (CFEqual(type, kCFProxyTypeAutoConfigurationURL) || CFEqual(type, kCFProxyTypeAutoConfigurationJavaScript))) {
            kind = -2;
        }
    }
    CFRelease(routes);
    return kind;
}
*/
import "C"

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/net/http/httpproxy"
)

// Only desktop update requests use this transport. Never change system or
// process proxy settings, and re-read them across VPN changes and redirects.
var macUpdateTransport = sync.OnceValue(func() *http.Transport {
	// Use the standard transport defaults, but keep connection limits and
	// proxy resolution local to the updater.
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	}
	tr := base.Clone()
	tr.MaxConnsPerHost = 2
	tr.IdleConnTimeout = 15 * time.Second
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		return resolveMacProxy(req, httpproxy.FromEnvironment(), systemProxy)
	}
	return tr
})

func (c Client) httpTransport() http.RoundTripper {
	if c.transport != nil || c.Product != "desktop" {
		return c.transport
	}
	return macUpdateTransport()
}

func resolveMacProxy(req *http.Request, cfg *httpproxy.Config, resolve func(*url.URL) (string, error)) (*url.URL, error) {
	if req.URL.Scheme == "https" && cfg.HTTPSProxy == "" {
		proxy, err := resolve(req.URL)
		if err != nil {
			return nil, err
		}
		cfg.HTTPSProxy = proxy
	}
	return cfg.ProxyFunc()(req.URL)
}

func systemProxy(target *url.URL) (string, error) {
	origin := C.CString(target.Scheme + "://" + target.Host + "/")
	defer C.free(unsafe.Pointer(origin))
	var host [1024]C.char
	var port C.int
	kind := C.macProxy(origin, &host[0], C.int(len(host)), &port)
	if kind == 0 {
		return "", nil
	}
	if kind == -2 {
		return "", errors.New("系统使用代理脚本，请为更新设置 HTTPS_PROXY")
	}
	name := C.GoString(&host[0])
	if kind < 0 || port <= 0 || port > 65535 || name == "" || strings.ContainsAny(name, "/?#@%[] \t\r\n") || strings.Contains(name, ":") && net.ParseIP(name) == nil {
		return "", errors.New("无法读取系统代理，已暂停本次更新连接")
	}
	scheme := "http"
	if kind == 2 {
		scheme = "socks5"
	}
	return scheme + "://" + net.JoinHostPort(name, strconv.Itoa(int(port))), nil
}
