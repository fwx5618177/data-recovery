package updater

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"time"
)

// A single-use ticket binds the outcome to an offer, not an installation.
// Never send a device identifier, filename, error text, document or scan data.
type eventRecord struct {
	CreatedAt string `json:"createdAt,omitempty"`
	ID        string `json:"id"`
	Channel   string `json:"channel"`
	Version   string `json:"version"`
	Sequence  int64  `json:"sequence"`
	Status    string `json:"status"`
	Product   string `json:"product"`
	Ticket    string `json:"ticket"`
}

var validEventID = regexp.MustCompile("^[a-f0-9]{32}$")

func validTicket(ticket string) bool {
	if len(ticket) != 75 {
		return false
	}
	b, e := base64.RawURLEncoding.Strict().DecodeString(ticket)
	return e == nil && len(b) == 56
}

func (c Client) remember(o *offer) bool {
	if !validTicket(o.ticket) || ControlURL == "" {
		return false
	}
	prefs, e := Settings(c.Product)
	if e != nil || !prefs.Telemetry {
		return false
	}
	ev := eventRecord{CreatedAt: time.Now().UTC().Format(time.RFC3339Nano), ID: randomHex(16), Channel: o.Channel, Version: o.LatestVersion, Sequence: o.Sequence, Product: c.Product, Ticket: o.ticket}
	return writeRecord(c.Product, "event.json", ev) == nil
}

func (c Client) reportFailure(ctx context.Context, o *offer) {
	if ctx.Err() != nil {
		return
	}
	if c.remember(o) {
		_ = c.emit(ctx, "download_failed")
	}
}

func (c Client) Flush(ctx context.Context) error { return c.emit(ctx, "") }
func (c Client) emit(ctx context.Context, outcome string) error {
	if ControlURL == "" || autoDisabled() {
		return nil
	}
	prefs, e := Settings(c.Product)
	if e != nil || !prefs.Telemetry {
		return e
	}
	var ev eventRecord
	e = readRecord(c.Product, "event.json", &ev)
	if os.IsNotExist(e) || e == nil && ev.Ticket == "" {
		return nil
	}
	if e != nil {
		return e
	}
	if ev.Channel != prefs.Channel {
		return nil
	}
	if ev.Product != c.Product || !validProduct(ev.Product) || !versionPattern.MatchString(ev.Version) || !validChannel(ev.Channel) || !validTicket(ev.Ticket) || !validEventID.MatchString(ev.ID) || ev.Sequence <= 0 || !slices.Contains([]string{"", "download_failed", "installed", "crashed", "failed"}, ev.Status) {
		return errManifest
	}
	if outcome != "" {
		ev.Status = outcome
		if e = writeRecord(c.Product, "event.json", ev); e != nil {
			return e
		}
	} else if ev.Status == "" {
		st, err := LastInstall(c.Product)
		if err != nil || st == nil || st.Version != ev.Version {
			return err
		}
		started, e1 := time.Parse(time.RFC3339Nano, ev.CreatedAt)
		completed, e2 := time.Parse(time.RFC3339Nano, st.Time)
		if e1 != nil || e2 != nil || completed.Before(started) {
			return nil
		}
		switch st.Status {
		case "installed":
			ev.Status = "installed"
		case "rolled-back":
			ev.Status = "crashed"
		case "failed", "rollback-failed":
			ev.Status = "failed"
		default:
			return nil
		}
	}
	base, e := controlBase()
	if e != nil {
		return e
	}
	ev.CreatedAt = ""
	data, e := json.Marshal(ev)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/events", bytes.NewReader(data))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	h := http.Client{Timeout: 4 * time.Second, Transport: c.httpTransport(), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := h.Do(req)
	if e != nil {
		return errors.New("统计服务连接失败")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusGone {
		return errors.New("统计服务未确认")
	}
	var current eventRecord
	if readRecord(c.Product, "event.json", &current) == nil && current.ID == ev.ID {
		return writeRecord(c.Product, "event.json", eventRecord{})
	}
	return nil
}
