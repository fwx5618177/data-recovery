package updatecontrol

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// No HTTP management routes. Use a dedicated service account; the database
// contains only public release metadata, aggregate totals and short-lived hashes.
type service struct {
	store    *Store
	key      ed25519.PrivateKey
	tickets  [32]byte
	mu       sync.Mutex
	minute   int64
	budget   map[[32]byte]int
	requests int
}

func (s *Store) Handler(key ed25519.PrivateKey) (http.Handler, error) {
	if len(key) != ed25519.PrivateKeySize || !bytes.Equal(key[ed25519.SeedSize:], s.online) {
		return nil, errKey
	}
	derived := ed25519.NewKeyFromSeed(key[:ed25519.SeedSize])
	if !bytes.Equal(derived, key) {
		return nil, errKey
	}
	h := &service{store: s, key: derived}
	mac := hmac.New(sha256.New, key[:ed25519.SeedSize])
	mac.Write([]byte("update-control/v1/tickets"))
	copy(h.tickets[:], mac.Sum(nil))
	return h, nil
}

func (h *service) allow(remote string, now time.Time) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	minute := now.Unix() / 60
	mac := hmac.New(sha256.New, h.tickets[:])
	fmt.Fprintf(mac, "limit:%d:%s", minute, host)
	k := [32]byte(mac.Sum(nil))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.budget == nil || h.minute != minute {
		h.minute = minute
		h.budget = make(map[[32]byte]int)
		h.requests = 0
	}
	// No X-Forwarded-For trust. Hashes, not IPs, live for one minute in RAM.
	if h.requests >= 1200 || h.budget[k] >= 120 {
		return false
	}
	h.requests++
	h.budget[k]++
	return true
}

func (h *service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !h.allow(r.RemoteAddr, h.store.now()) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if channel, ok := strings.CutPrefix(r.URL.Path, "/v1/manifest/"); ok && channelOK(channel) && r.Method == http.MethodGet {
		h.serveManifest(w, r, channel)
		return
	}
	if r.URL.Path != "/v1/events" || r.Method != http.MethodPost {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || r.Header.Get("Content-Encoding") != "" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2048))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	var e event
	if !decodeEvent(raw, &e) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.WriteHeader(h.receive(r.Context(), e))
}

func (h *service) serveManifest(w http.ResponseWriter, r *http.Request, channel string) {
	var body []byte
	var ticket string
	err := h.store.transaction(r.Context(), func(tx *sql.Tx) error {
		c, err := stateFor(tx, channel)
		if err != nil {
			return err
		}
		m, data, err := h.store.manifest(tx, c, h.store.now())
		if err != nil {
			return err
		}
		body = data
		if !c.Paused {
			var nonce [24]byte
			binary.BigEndian.PutUint64(nonce[:8], uint64(m.ExpiresAt.Unix()))
			if _, err = rand.Read(nonce[8:]); err != nil {
				return err
			}
			token := h.ticket(nonce[:], c.Channel, c.Version, c.Sequence)
			ticket = base64.RawURLEncoding.EncodeToString(token)
		}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Update-Signature", base64.StdEncoding.EncodeToString(ed25519.Sign(h.key, body)))
	if ticket != "" {
		w.Header().Set("X-Update-Ticket", ticket)
	}
	_, _ = w.Write(body)
}

func (h *service) ticket(nonce []byte, ch, version string, sequence int64) []byte {
	mac := hmac.New(sha256.New, h.tickets[:])
	mac.Write(nonce)
	fmt.Fprintf(mac, ":%s:%s:%d", ch, version, sequence)
	return mac.Sum(nonce)
}

type event struct {
	ID       string `json:"id"`
	Channel  string `json:"channel"`
	Version  string `json:"version"`
	Sequence int64  `json:"sequence"`
	Status   string `json:"status"`
	Product  string `json:"product"`
	Ticket   string `json:"ticket"`
}

// Strict flat schema. Reject duplicate fields and arbitrary diagnostic strings.
func decodeFields(b []byte, fields map[string]any) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	tok, err := d.Token()
	if err != nil || tok != json.Delim('{') {
		return false
	}

	for d.More() {
		field, err := d.Token()
		name, ok := field.(string)
		var raw json.RawMessage
		if err != nil || !ok || fields[name] == nil || d.Decode(&raw) != nil || bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	if _, err = d.Token(); err != nil || len(fields) != 0 {
		return false
	}
	if _, err = d.Token(); err != io.EOF {
		return false
	}
	return true
}

func decodeEvent(b []byte, e *event) bool {
	fields := map[string]any{"id": &e.ID, "channel": &e.Channel, "version": &e.Version, "sequence": &e.Sequence, "status": &e.Status, "product": &e.Product, "ticket": &e.Ticket}
	if !decodeFields(b, fields) {
		return false
	}
	if !channelOK(e.Channel) || e.Sequence < 1 || e.Version == "" || len(e.Version) > 64 ||
		(e.Product != "desktop" && e.Product != "cli") || len(e.ID) != 32 || e.ID != strings.ToLower(e.ID) {
		return false
	}
	_, err := hex.DecodeString(e.ID)
	return err == nil && new(Metrics).record(e.Status) == nil
}

func (h *service) receive(ctx context.Context, e event) int {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(e.Ticket)
	if err != nil || len(raw) != 56 || !hmac.Equal(raw, h.ticket(raw[:24:24], e.Channel, e.Version, e.Sequence)) {
		return http.StatusForbidden
	}
	until := int64(binary.BigEndian.Uint64(raw[:8]))
	if until <= h.store.now().Unix() {
		return http.StatusGone
	}
	// Domain-separated keyed hashes reduce correlation and prevent recovering
	// deliberately nonrandom client-provided IDs from a leaked state file.
	digest := func(value string) []byte {
		mac := hmac.New(sha256.New, h.tickets[:])
		mac.Write([]byte(value))
		return mac.Sum(nil)
	}
	id := digest("id:" + e.Channel + ":" + e.Version + ":" + e.ID)
	token := digest("ticket:" + base64.RawURLEncoding.EncodeToString(raw))
	status := http.StatusNoContent
	err = h.store.transaction(ctx, func(tx *sql.Tx) error {
		now := h.store.now()
		if until <= now.Unix() {
			status = http.StatusGone
			return nil
		}
		c, err := stateFor(tx, e.Channel)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM used WHERE expires<=?", now.Unix()); err != nil {
			return err
		}
		res, err := tx.Exec("INSERT OR IGNORE INTO used VALUES(?,?,?)", id, token, until)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		} // idempotent retries
		if e.Sequence != c.Sequence {
			return h.store.lateReport(tx, c, e, now)
		}
		if err = c.Summary.add(e); err != nil {
			return err
		}
		return h.store.evaluate(tx, c, now, true)
	})
	if errors.Is(err, errEvent) {
		return http.StatusBadRequest
	}
	if err != nil {
		return http.StatusServiceUnavailable
	}
	return status
}

var errEvent = errors.New("event does not match issued release")

func (s *Summary) add(e event) error {
	m := s.Products[e.Product]
	if s.Paused || s.Version != e.Version || m == nil || m.record(e.Status) != nil {
		return errEvent
	}
	return s.Total.record(e.Status)
}

// Late results update their original cohort. They can stop the same version,
// but cannot promote it or poison the metrics of a replacement release.
func (s *Store) lateReport(tx *sql.Tx, c State, e event, now time.Time) error {
	var raw []byte
	if err := tx.QueryRow("SELECT report FROM history WHERE channel=? AND sequence=?", e.Channel, e.Sequence).Scan(&raw); err != nil {
		return err
	}
	var summary Summary
	if err := json.Unmarshal(raw, &summary); err != nil {
		return err
	}
	if err := summary.add(e); err != nil {
		return err
	}
	data, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE history SET report=? WHERE channel=? AND sequence=?", data, e.Channel, e.Sequence); err != nil {
		return err
	}
	old := State{Summary: summary, Policy: c.Policy}
	if c.Version == e.Version && !c.Paused && old.decision(now) == "stop" {
		return s.stop(tx, c, now)
	}
	return nil
}
