package usecase

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// « Votre Wi-Fi est resté ouvert » (RFC-007 D4, D9, #109): 10 minutes after
// an add window nobody closed again, the household is told once, on
// WhatsApp and in a notification, whatever the relay's heartbeats repeat.

type leftOpenRepo struct {
	*fakeRepo
	mu      sync.Mutex
	claimed map[string]bool
}

func (r *leftOpenRepo) ClaimWiFiLeftOpen(_ context.Context, tenantID string, until, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := tenantID + "|" + until.UTC().Format(time.RFC3339)
	if r.claimed[k] {
		return false, nil
	}
	r.claimed[k] = true
	return true, nil
}

func TestAlerts_WiFiLeftOpenIsSentOnce(t *testing.T) {
	base, n, p, _, uc := bench()
	repo := &leftOpenRepo{fakeRepo: base, claimed: map[string]bool{}}
	uc.Repo = repo
	until := t0.Add(-11 * time.Minute)
	for range 3 { // a heartbeat every 20 s says the same
		if err := uc.WiFiLeftOpen(context.Background(), tenantA, until); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.texts) != 1 || n.texts[0] != ComposeWiFiLeftOpen() {
		t.Fatalf("WhatsApp sent %q, want the message once", n.texts)
	}
	if len(p.msgs) != 2 { // both installations of the household, once each
		t.Fatalf("pushed %d, want 2", len(p.msgs))
	}
	if m := p.msgs[0]; m.Title != PushTitleWiFiLeftOpen || m.Data["kind"] != "wifi_left_open" || m.Data["tenantId"] != tenantA {
		t.Errorf("push = %+v", m)
	}
	// The next window that stays open is told again.
	if err := uc.WiFiLeftOpen(context.Background(), tenantA, t0); err != nil {
		t.Fatal(err)
	}
	if len(n.texts) != 2 {
		t.Fatalf("a second window left open was not told: %q", n.texts)
	}
	if !strings.Contains(ComposeWiFiLeftOpen(), "votre Wi-Fi est resté ouvert avec mot de passe") {
		t.Errorf("text %q", ComposeWiFiLeftOpen())
	}
}

// #132: the reserved Wi-Fi opened outside Kergui (the box's page, a phone at
// home). The household is told once per opening, on WhatsApp with the short
// reply « REFERMER », and in a notification; Kergui never closes it alone.
func (r *leftOpenRepo) ClaimWiFiFoundOpen(_ context.Context, tenantID string, since, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k := "found|" + tenantID + "|" + since.UTC().Format(time.RFC3339)
	if r.claimed[k] {
		return false, nil
	}
	r.claimed[k] = true
	return true, nil
}

func TestAlerts_WiFiFoundOpenIsSentOnce(t *testing.T) {
	base, n, p, _, uc := bench()
	repo := &leftOpenRepo{fakeRepo: base, claimed: map[string]bool{}}
	uc.Repo = repo
	since := t0.Add(-time.Minute)
	for range 3 { // a heartbeat every 20 s says the same
		if err := uc.WiFiFoundOpen(context.Background(), tenantA, since); err != nil {
			t.Fatal(err)
		}
	}
	if len(n.texts) != 1 || n.texts[0] != ComposeWiFiFoundOpen() {
		t.Fatalf("WhatsApp sent %q, want the message once", n.texts)
	}
	if !strings.Contains(n.texts[0], "le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ?") ||
		!strings.Contains(n.texts[0], "REFERMER") {
		t.Errorf("text %q", n.texts[0])
	}
	if len(p.msgs) != 2 {
		t.Fatalf("pushed %d, want 2", len(p.msgs))
	}
	if m := p.msgs[0]; m.Title != PushTitleWiFiFoundOpen || m.Data["kind"] != "wifi_found_open" || m.Data["tenantId"] != tenantA {
		t.Errorf("push = %+v", m)
	}
	// Another opening is told again.
	if err := uc.WiFiFoundOpen(context.Background(), tenantA, t0); err != nil {
		t.Fatal(err)
	}
	if len(n.texts) != 2 {
		t.Fatalf("a second opening was not told: %q", n.texts)
	}
}
