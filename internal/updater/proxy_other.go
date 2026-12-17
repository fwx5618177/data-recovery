//go:build !darwin || !cgo

package updater

import "net/http"

func (c Client) httpTransport() http.RoundTripper { return c.transport }
