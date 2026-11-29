package e2e

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// The reserved Wi-Fi through the hub (RFC-007 D4, D9, #109), with a real
// relay: the owner signed an add window that ended 11 minutes ago, the box
// model's writes are not validated so the relay cannot close it again, and
// its heartbeat says so every round. The household is told once, on
// WhatsApp, « Votre Wi-Fi est resté ouvert ».
func TestE2E_WiFiLeftOpenIsToldOnce(t *testing.T) {
	w := newWriteWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.owner.registerNetwork(w.boxPin)
	w.owner.publishBundle(w.boxPin)
	w.box.Join(mockrouter.Station{MAC: relayMAC, Hostname: "PC-du-relais", IP: "192.168.1.50", AP: "DEV.WIFI.AP1"})
	// The relay's API: the networks of the window still open, and no use case
	// to close them again (the PC relay has none yet, #101 will validate the
	// writes).
	_, state := w.startRelayWrapped(ctx, w.owner.invite("pc"), "pc", "192.168.1.50", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/wifi/lock" {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = rw.Write([]byte(`{"state":"open","window":{"until":""}}`))
				return
			}
			next.ServeHTTP(rw, r)
		})
	})
	w.owner.publishBundleWith(w.boxPin, []trust.Relay{trustRelay(state, "pc", t)}, nil, nil)
	w.optIn(t, ownerPhone)

	until := time.Now().UTC().Add(-11 * time.Minute).Truncate(time.Second)
	signed, err := trust.Sign(w.owner.keys, trust.DomainPolicy, trust.Policy{
		TenantID: w.owner.tenantID, Version: 1, IssuedAt: time.Now().UTC(),
		WiFiWindow: &trust.WiFiWindow{Box: w.boxPin, APs: []string{"DEV.WIFI.AP1"}, Start: until.Add(-5 * time.Minute), Until: until},
	})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := w.owner.call("PUT", w.owner.tenantPath("relay-policy"), map[string]any{
		"payload": signed.Payload, "sig": signed.Sig,
	}); code != http.StatusNoContent {
		t.Fatalf("PUT relay-policy = %d %v", code, body)
	}

	leftOpen := func() int {
		n := 0
		for _, s := range w.notifier.Sent() {
			if s.To == ownerPhone && strings.Contains(s.Text, "votre Wi-Fi est resté ouvert avec mot de passe") {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(45 * time.Second)
	for leftOpen() == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if leftOpen() != 1 {
		t.Fatalf("the household was not told its Wi-Fi stayed open (%d messages)", leftOpen())
	}
	// More heartbeats say the same: still one message.
	time.Sleep(5 * w.timings.Heartbeat)
	if n := leftOpen(); n != 1 {
		t.Fatalf("told %d times, want once", n)
	}
	if n := countRows(t, `SELECT count(*) FROM hub_wifi_left_open WHERE tenant_id = $1`, w.owner.tenantID); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
}

// #132 through the hub, with a real relay: its core finds the Wi-Fi the
// household reserved opened outside Kergui, and its heartbeat says since
// when, every round. The household is told once, on WhatsApp, « Le Wi-Fi a
// été ouvert en dehors de Kergui. Le refermer ? »; « REFERMER » is a reply
// the hub understands and hands to the relay, which decides.
func TestE2E_WiFiFoundOpenIsToldOnce(t *testing.T) {
	w := newWriteWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.owner.registerNetwork(w.boxPin)
	w.owner.publishBundle(w.boxPin)
	w.box.Join(mockrouter.Station{MAC: relayMAC, Hostname: "PC-du-relais", IP: "192.168.1.50", AP: "DEV.WIFI.AP1"})
	since := time.Now().UTC().Add(-time.Minute).Truncate(time.Second).Format(time.RFC3339)
	_, state := w.startRelayWrapped(ctx, w.owner.invite("pc"), "pc", "192.168.1.50", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/api/wifi/lock" {
				rw.Header().Set("Content-Type", "application/json")
				_, _ = rw.Write([]byte(`{"state":"open","window":{"until":""},"found_open":true,"found_open_since":"` + since + `"}`))
				return
			}
			next.ServeHTTP(rw, r)
		})
	})
	w.owner.publishBundleWith(w.boxPin, []trust.Relay{trustRelay(state, "pc", t)}, nil, nil)
	w.optIn(t, ownerPhone)

	foundOpen := func() int {
		n := 0
		for _, s := range w.notifier.Sent() {
			if s.To == ownerPhone && strings.Contains(s.Text, "le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ?") {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(45 * time.Second)
	for foundOpen() == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if foundOpen() != 1 {
		t.Fatalf("the household was not told its Wi-Fi was opened outside Kergui (%d messages)", foundOpen())
	}
	time.Sleep(5 * w.timings.Heartbeat)
	if n := foundOpen(); n != 1 {
		t.Fatalf("told %d times, want once", n)
	}
	if n := countRows(t, `SELECT count(*) FROM hub_wifi_found_open WHERE tenant_id = $1`, w.owner.tenantID); n != 1 {
		t.Errorf("%d rows, want 1", n)
	}
	answer := w.reply(t, ownerPhone, "REFERMER", "")
	if strings.Contains(answer, "Je n'ai pas compris") || strings.Contains(answer, "rien à refermer") {
		t.Fatalf("« REFERMER » answered %q", answer)
	}
}
