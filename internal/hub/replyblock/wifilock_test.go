package replyblock

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	agentsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents/domain"
	alertsusecase "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/hubkey"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay"
	relaydomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// WhatsApp « OK » on a Wi-Fi reserved to the house (RFC-007 D9, #109, audit
// R11): the approval must reach the box. During an add window the hub asks
// the relay with its narrow key, and the relay decides (it saw the device
// arrive during the window the owner signed); outside a window the
// household is sent to the app; an open Wi-Fi is as before.

// fakeRunner is the relay's answer to the narrow key's command.
type fakeRunner struct {
	got []relay.RunParams
	out relay.Outcome
}

func (f *fakeRunner) Run(_ context.Context, p relay.RunParams) (relay.Outcome, error) {
	f.got = append(f.got, p)
	return f.out, nil
}

// delegatedTrust is a household whose bundle delegates hub_block to key.
type delegatedTrust struct{ bundle agentsdomain.TrustBundle }

func (d delegatedTrust) GetBundle(context.Context, string) (agentsdomain.TrustBundle, error) {
	return d.bundle, nil
}

func lockService(t *testing.T, lock relaydomain.WiFiLock, out relay.Outcome) (*Service, *fakeRunner, *[]string) {
	t.Helper()
	keys, err := hubkey.New(bytes.Repeat([]byte{7}, hubkey.MinSeedLen))
	if err != nil {
		t.Fatal(err)
	}
	key, err := keys.For(tenant)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b := trust.Bundle{TenantID: tenant, Version: 1, Owner: owner.Public()}
	if err := b.DelegateHubKey(key.Public(), "WhatsApp"); err != nil {
		t.Fatal(err)
	}
	signed, err := trust.Sign(owner, trust.DomainBundle, b)
	if err != nil {
		t.Fatal(err)
	}
	s, approved := service(&fakeAlerts{alert: alertOf(1)})
	runner := &fakeRunner{out: out}
	s.cfg.Keys, s.cfg.Commands, s.enabled = keys, runner, true
	s.cfg.Trust = delegatedTrust{bundle: agentsdomain.TrustBundle{TenantID: tenant, Version: 1, Payload: signed.Payload, Sig: signed.Sig}}
	s.cfg.WiFiLock = func(context.Context, string) (relaydomain.WiFiLock, error) { return lock, nil }
	return s, runner, approved
}

func refusalBody(code string) json.RawMessage {
	b, _ := json.Marshal(map[string]string{"error": "refused", "code": code})
	return b
}

func TestReply_OKOnAReservedWiFiSendsToTheApp(t *testing.T) {
	now := t0.Add(time.Minute) // the service's clock
	for _, lock := range []relaydomain.WiFiLock{
		{State: relaydomain.WiFiLockClosed},
		// The window is over, nobody closed it again yet.
		{State: relaydomain.WiFiLockWindow, Until: now.Add(-time.Second)},
	} {
		s, runner, approved := lockService(t, lock, relay.Outcome{})
		answer := reply(t, s, "OK")
		if answer != alertsusecase.ComposeReservedWiFi {
			t.Errorf("%+v: answer %q, want R11", lock, answer)
		}
		if len(*approved) != 0 || len(runner.got) != 0 {
			t.Errorf("%+v: approved %v, sent %d commands; want neither", lock, *approved, len(runner.got))
		}
	}
}

func TestReply_OKDuringTheWindowAsksTheRelay(t *testing.T) {
	now := t0.Add(time.Minute)
	window := relaydomain.WiFiLock{State: relaydomain.WiFiLockWindow, Until: now.Add(3 * time.Minute)}
	device := alertOf(1).Devices[0]

	s, runner, approved := lockService(t, window, relay.Outcome{Answered: true, Status: http.StatusOK})
	answer := reply(t, s, "OK")
	if len(runner.got) != 1 {
		t.Fatalf("sent %d commands, want 1", len(runner.got))
	}
	p := runner.got[0]
	cmd, err := p.Signed.Unverified()
	if err != nil {
		t.Fatal(err)
	}
	if p.WantMethod != http.MethodPut || p.WantPath != "/api/approvals/"+device.MAC || cmd.Method != http.MethodPut ||
		cmd.Path != p.WantPath || cmd.TenantID != tenant || p.IssuerUserID != owner {
		t.Fatalf("command = %+v, %+v", p, cmd)
	}
	if len(*approved) != 1 || !strings.Contains(answer, "est autorisé") {
		t.Fatalf("approved %v, answer %q", *approved, answer)
	}

	// The relay refuses: nothing is recorded as « Autorisé », and the
	// household is told why in its words.
	for code, want := range map[string]string{
		"not_arrived": "pas vu arriver",
		"window_over": alertsusecase.ComposeReservedWiFi,
		"unverified":  "pas encore autoriser",
	} {
		status := http.StatusForbidden
		if code == "unverified" {
			status = http.StatusNotImplemented
		}
		s, _, approved := lockService(t, window, relay.Outcome{Answered: true, Status: status, Body: refusalBody(code)})
		answer := reply(t, s, "OK")
		if len(*approved) != 0 || !strings.Contains(answer, want) {
			t.Errorf("%s: approved %v, answer %q", code, *approved, answer)
		}
	}

	// No relay answered in time: pending, nothing recorded yet.
	s, _, approved = lockService(t, window, relay.Outcome{})
	if answer := reply(t, s, "OK"); len(*approved) != 0 || !strings.HasPrefix(answer, "⏳") {
		t.Errorf("pending: approved %v, answer %q", *approved, answer)
	}
}

func TestReply_OKOnAnOpenWiFiIsAsBefore(t *testing.T) {
	for _, lock := range []relaydomain.WiFiLock{{State: relaydomain.WiFiLockOpen}, {}} {
		s, runner, approved := lockService(t, lock, relay.Outcome{})
		if answer := reply(t, s, "OK"); len(*approved) != 1 || len(runner.got) != 0 || !strings.Contains(answer, "est autorisé") {
			t.Errorf("%+v: approved %v, %d commands, answer %q", lock, *approved, len(runner.got), answer)
		}
	}
}

// « REFERMER » on WhatsApp (#132): the household's reserved Wi-Fi, opened
// outside Kergui, is reserved again by the relay. The hub asks it with its
// narrow key only while the relay says the Wi-Fi is found open, for an admin
// of the household; the relay checks again and decides.
func TestReply_ReserveAgainAsksTheRelay(t *testing.T) {
	opened := relaydomain.WiFiLock{State: relaydomain.WiFiLockOpen, FoundOpen: t0}
	s, runner, _ := lockService(t, opened, relay.Outcome{Answered: true, Status: http.StatusOK, Body: json.RawMessage(`{"reserved":true}`)})
	if answer := reply(t, s, "REFERMER"); answer != alertsusecase.ComposeReservedAgain {
		t.Fatalf("answer %q", answer)
	}
	if len(runner.got) != 1 {
		t.Fatalf("sent %d commands, want 1", len(runner.got))
	}
	p := runner.got[0]
	cmd, err := p.Signed.Unverified()
	if err != nil {
		t.Fatal(err)
	}
	if p.WantMethod != http.MethodPost || p.WantPath != trust.PathWiFiLockClose || cmd.Method != http.MethodPost ||
		cmd.Path != trust.PathWiFiLockClose || cmd.TenantID != tenant || p.IssuerUserID != owner {
		t.Fatalf("command = %+v, %+v", p, cmd)
	}

	// The relay refuses: the household is told why, in its words.
	for code, want := range map[string]string{
		"unverified":     "pas encore le faire par message",
		"not_found_open": alertsusecase.ComposeNothingToReserve,
		"owner_at_home":  "quelqu'un de la maison",
	} {
		s, _, _ := lockService(t, opened, relay.Outcome{Answered: true, Status: http.StatusConflict, Body: refusalBody(code)})
		if answer := reply(t, s, "REFERMER"); !strings.Contains(answer, want) {
			t.Errorf("%s: answer %q", code, answer)
		}
	}
	// No relay answered in time.
	s, _, _ = lockService(t, opened, relay.Outcome{})
	if answer := reply(t, s, "REFERMER"); answer != alertsusecase.ComposeReservePending {
		t.Errorf("pending: answer %q", answer)
	}
}

func TestReply_ReserveAgainWithNothingOpen(t *testing.T) {
	for _, lock := range []relaydomain.WiFiLock{
		{State: relaydomain.WiFiLockClosed}, {State: relaydomain.WiFiLockOpen}, {},
		{State: relaydomain.WiFiLockWindow, Until: t0.Add(time.Hour)},
	} {
		s, runner, _ := lockService(t, lock, relay.Outcome{})
		if answer := reply(t, s, "le refermer"); answer != alertsusecase.ComposeNothingToReserve || len(runner.got) != 0 {
			t.Errorf("%+v: answer %q, %d commands", lock, answer, len(runner.got))
		}
	}
}

func TestReply_ReserveAgainNeedsAnAdminAndTheHubKey(t *testing.T) {
	opened := relaydomain.WiFiLock{State: relaydomain.WiFiLockOpen, FoundOpen: t0}
	s, runner, _ := lockService(t, opened, relay.Outcome{Answered: true, Status: http.StatusOK})
	s.cfg.IsAdmin = func(context.Context, string, string) (bool, error) { return false, nil }
	if answer := reply(t, s, "REFERMER"); len(runner.got) != 0 || !strings.Contains(answer, "ne peut") {
		t.Errorf("a viewer: answer %q, %d commands", answer, len(runner.got))
	}
	s, runner, _ = lockService(t, opened, relay.Outcome{Answered: true, Status: http.StatusOK})
	s.enabled = false
	if answer := reply(t, s, "REFERMER"); len(runner.got) != 0 || !strings.Contains(answer, "pas encore le faire par message") {
		t.Errorf("no hub key: answer %q, %d commands", answer, len(runner.got))
	}
}
