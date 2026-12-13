package updater

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func (l *clientLab) telemetry(on bool) {
	l.t.Helper()
	err := SetSettings("cli", Preferences{Channel: "stable", Mode: "notify", IntervalMinutes: 30, Telemetry: on})
	if err != nil {
		l.t.Fatal(err)
	}
}

func (l *clientLab) currentEvent() eventRecord {
	l.t.Helper()
	var ev eventRecord
	if err := readRecord("cli", "event.json", &ev); err != nil && !os.IsNotExist(err) {
		l.t.Fatal(err)
	}
	return ev
}

func (l *clientLab) inspectEvent() *offer {
	l.t.Helper()
	o, err := l.client.inspect(l.t.Context())
	if err != nil {
		l.t.Fatal(err)
	}
	return o
}

func TestOutcomeConsentRetryAndPrivacy(t *testing.T) {
	l := newClientLab(t, true)
	ctx := t.Context()
	o := l.inspectEvent()
	if l.client.remember(o) {
		t.Fatal("telemetry on by default")
	}
	l.client.reportFailure(ctx, o)
	if l.currentEvent().Ticket != "" {
		t.Fatal("unexpected retained event")
	}
	l.telemetry(true)
	var sent [][]byte
	l.onReport = func(b []byte) int {
		sent = append(sent, bytes.Clone(b))
		if len(sent) == 1 {
			return 503
		}
		return 204
	}
	l.payload[0] ^= 1
	if _, err := l.client.Stage(ctx, "", nil); err == nil {
		t.Fatal("damaged payload accepted")
	}
	ev := l.currentEvent()
	if ev.Ticket == "" || ev.Status != "download_failed" || len(sent) != 1 {
		t.Fatal("failed delivery was not queued")
	}
	noTicket := *o
	noTicket.ticket = ""
	l.client.reportFailure(ctx, &noTicket)
	if len(sent) != 1 || l.currentEvent().ID != ev.ID {
		t.Fatal("missing ticket overwrote a previous outcome")
	}
	if err := l.client.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if l.currentEvent().ID != "" || len(sent) != 2 || !bytes.Equal(sent[0], sent[1]) {
		t.Fatal("retry must send the same event exactly once")
	}
	var fields map[string]any
	if err := json.Unmarshal(sent[0], &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 7 || fields["version"] != l.source.Version || fields["product"] != "cli" ||
		fields["ticket"] != o.ticket || fields["id"] != ev.ID || fields["status"] != "download_failed" ||
		fields["sequence"] != float64(l.source.Sequence) || fields["channel"] != "stable" {
		t.Fatal("unexpected outbound fields")
	}
	if err := l.client.Flush(ctx); err != nil || len(sent) != 2 {
		t.Fatal("repeated acknowledged report", err)
	}
	if !l.client.remember(o) {
		t.Fatal("missing valid event")
	}
	l.telemetry(false)
	if l.currentEvent().ID != "" {
		t.Fatal("opt-out retained event")
	}
	if err := l.client.Flush(ctx); err != nil || len(sent) != 2 {
		t.Fatal("unexpected report after opt-out", err)
	}
}

func TestOutcomeIgnoresStaleInstallAndExpires(t *testing.T) {
	l := newClientLab(t, true)
	l.telemetry(true)
	ctx := t.Context()
	sent := 0
	l.onReport = func(b []byte) int {
		sent++
		var record eventRecord
		if err := json.Unmarshal(b, &record); err != nil || record.Status != "crashed" {
			t.Fatal("wrong terminal event", err)
		}
		return 410
	}
	status := installation{Last: InstallStatus{Product: "cli", Version: l.source.Version, Status: "rolled-back", Time: l.now.Add(-time.Hour).Format(time.RFC3339Nano)}}
	if err := writeRecord("cli", stateName, status); err != nil {
		t.Fatal(err)
	}
	_ = l.stage()
	if l.currentEvent().Ticket != "" {
		t.Fatal("staging is not an install attempt")
	}
	if !l.client.remember(l.inspectEvent()) {
		t.Fatal("no event recorded")
	}
	if err := l.client.Flush(ctx); err != nil || sent != 0 {
		t.Fatal("stale attempt counted", err)
	}
	status.Last.Time = time.Now().UTC().Format(time.RFC3339Nano)
	if err := writeRecord("cli", stateName, status); err != nil {
		t.Fatal(err)
	}
	if err := l.client.Flush(ctx); err != nil || sent != 1 || l.currentEvent().Ticket != "" {
		t.Fatal("expired ticket should be discarded", err)
	}
}

func TestOutcomeRejectsUntrustedFields(t *testing.T) {
	l := newClientLab(t, true)
	l.telemetry(true)
	if !l.client.remember(l.inspectEvent()) {
		t.Fatal("missing event")
	}
	base := l.currentEvent()
	base.Status = "installed"
	for _, change := range []func(*eventRecord){
		func(e *eventRecord) { e.Status = "/home/operator/private.csv" },
		func(e *eventRecord) { e.Product = "desktop" },
		func(e *eventRecord) { e.ID = "XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX" },
		func(e *eventRecord) { e.Sequence = -1 },
		func(e *eventRecord) { e.Ticket = "malformed" },
		func(e *eventRecord) { e.Version = "private document" },
	} {
		bad := base
		change(&bad)
		if err := writeRecord("cli", "event.json", bad); err != nil {
			t.Fatal(err)
		}
		if err := l.client.Flush(t.Context()); err == nil {
			t.Fatal("local corruption not rejected")
		}
	}
	if err := writeRecord("cli", "event.json", base); err != nil {
		t.Fatal(err)
	}
	if err := SetSettings("cli", Preferences{Mode: "notify", Channel: "beta", IntervalMinutes: 30, Telemetry: true}); err != nil {
		t.Fatal(err)
	}
	if l.currentEvent().Ticket != "" {
		t.Fatal("switched channel retained event")
	}
}
