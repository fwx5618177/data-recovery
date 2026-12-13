package updater

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type archiveTransport struct {
	lab      *clientLab
	archived Manifest
	tampered bool
}

func (a *archiveTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	prefix := "https://github.com/owner/repo/releases/download/v1.0.0/update-stable.json"
	if !strings.HasPrefix(req.URL.String(), prefix) {
		return a.lab.RoundTrip(req)
	}
	raw, sig := encodeRelease(a.lab.t, a.archived, a.lab.release)
	w := httptest.NewRecorder()
	if req.URL.String() == prefix+".sig" {
		signature, e := base64.StdEncoding.DecodeString(sig)
		if e != nil {
			return nil, e
		}
		if a.tampered {
			signature[0] ^= 1
		}
		_, _ = w.Write(signature)
	} else {
		_, _ = w.Write(raw)
	}
	return w.Result(), nil
}

func TestFirstUpgradeRestoresAuthenticatedArchive(t *testing.T) {
	for _, managed := range []bool{false, true} {
		l := newClientLab(t, managed)
		p := l.stage()
		var state installation
		if e := state.record(*p, "installed"); e != nil {
			t.Fatal(e)
		}
		Version = p.Version
		a := &archiveTransport{lab: l, archived: l.source, tampered: true}
		a.archived.Version = "v1.0.0"
		a.archived.Sequence--
		l.client.transport = a
		s, e := l.client.Status()
		if e != nil || !s.RollbackAvailable || s.RollbackDownload != "v1.0.0" {
			t.Fatal(s, e)
		}
		if e = l.client.recoverPredecessor(t.Context(), state); e == nil || l.downloads != 1 {
			t.Fatal("unverified history", e)
		}
		a.tampered = false
		if e = l.client.recoverPredecessor(t.Context(), state); e != nil {
			t.Fatal(e)
		}
		if !RollbackAvailable("cli") {
			t.Fatal("restored release isn't verifiable")
		}
		l.source.MinimumVersion = "v2.0.0"
		l.source.Sequence++
		if _, e = l.client.Check(t.Context()); e != nil {
			t.Fatal(e)
		}
		if RollbackAvailable("cli") {
			t.Fatal("minimum version bypass")
		}
		// Exercise the installer's policy gate without depending on whether
		// the temporary go test executable has a trusted installation ACL.
		rollback := job{Product: l.client.Product, Rollback: "previous"}
		if _, e = rollback.candidate(); !errors.Is(e, ErrPolicyChanged) {
			t.Fatal("rollback with raised minimum", e)
		}
	}
}
