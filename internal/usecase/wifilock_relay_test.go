package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/discovery"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/catalog"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// The relay's side of the reserved Wi-Fi (RFC-007 D9, #109): the relay is
// another core, with its own database, which knows neither the household's
// approvals nor the window the owner's phone opened, only what the owner
// signed. So it never rebuilds the allow list: it adds one address, takes
// one off, or closes the signed window's networks again, keeping every rule
// the box holds.

const lkRelayIP = "192.168.1.60"

// relayLock is the relay's use case on the same box: its own database, the
// relay itself found by its address, no approvals and no household lists.
func relayLock(t *testing.T, r *lockRig, self port.SelfLocator) *usecase.WiFiLock {
	t.Helper()
	db, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	factory := catalog.New()
	return usecase.NewWiFiLock(factory, newVault(), discovery.New(factory, r.clock), sqlite.NewWiFiLockRepo(db), r.clock, r.log).
		WithSelf(self)
}

func relayRig(t *testing.T) (*lockRig, *usecase.WiFiLock) {
	t.Helper()
	r := newLockRig(t)
	r.box.Join(mockrouter.Station{MAC: lkRelay, IP: lkRelayIP, AP: lkAP1})
	return r, relayLock(t, r, fixedSelf{lkRelayIP})
}

// WhatsApp « OK » during the window the owner opened: the relay adds the
// guest on the window's networks, the window stays open, and its re-close at
// the deadline lets in the household and the guest, and nobody else.
func TestWiFiLock_RelayAdmitsDuringTheWindowAndClosesItAgain(t *testing.T) {
	r, relay := relayRig(t)
	ctx := context.Background()
	r.close(t)
	if _, err := r.uc.OpenWindow(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	ok, err := relay.Admit(ctx, r.in, domain.MustMAC(lkGuest), []string{lkAP1, lkAP5})
	if err != nil || !ok {
		t.Fatalf("Admit = %v, %v", ok, err)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Disabled", "Disabled"}) {
		t.Fatalf("modes = %v, want the window still open", got)
	}
	closed, err := relay.EndWindowOn(ctx, r.in, []string{lkAP1, lkAP5})
	if err != nil || !closed {
		t.Fatalf("EndWindowOn = %v, %v", closed, err)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Allow", "Allow"}) {
		t.Fatalf("modes after the deadline = %v", got)
	}
	r.wantAdmitted(t, map[string]bool{lkGuest: true, lkPhone: true, lkRelay: true, lkOwner: true, lkLaptop: true,
		"02:aa:cc:00:00:99": false})
	if r.log.count("réservé à la maison") == 0 {
		t.Errorf("journal: %v", r.log.lines)
	}
	r.noHazard(t)
}

// A co-owner away from home authorises a new phone while the Wi-Fi is
// reserved: added to the networks in Allow, nothing else changes.
func TestWiFiLock_RelayAdmitsOnTheReservedNetworks(t *testing.T) {
	r, relay := relayRig(t)
	ctx := context.Background()
	r.close(t)
	if ok, err := relay.Admit(ctx, r.in, domain.MustMAC(lkGuest), nil); err != nil || !ok {
		t.Fatalf("Admit = %v, %v", ok, err)
	}
	r.wantAdmitted(t, map[string]bool{lkGuest: true, lkPhone: true, lkLaptop: true})
	// Twice is harmless, and writes nothing.
	writes := r.box.WiFiWrites()
	if ok, err := relay.Admit(ctx, r.in, domain.MustMAC(lkGuest), nil); err != nil || !ok {
		t.Fatalf("Admit again = %v, %v", ok, err)
	}
	if r.box.WiFiWrites() != writes {
		t.Error("a second authorisation wrote the box")
	}
	r.noHazard(t)
}

// An open Wi-Fi: an authorisation writes nothing on the box (D5), and a
// network refusing devices (Ban) never gets an allow rule.
func TestWiFiLock_RelayAdmitWritesNothingOnAnOpenWiFi(t *testing.T) {
	r, relay := relayRig(t)
	ctx := context.Background()
	writes := r.box.WiFiWrites()
	if ok, err := relay.Admit(ctx, r.in, domain.MustMAC(lkGuest), nil); err != nil || ok {
		t.Fatalf("Admit on an open Wi-Fi = %v, %v; want nothing", ok, err)
	}
	r.box.SetWiFiPolicy(lkAP1, "Ban")
	if ok, err := relay.Admit(ctx, r.in, domain.MustMAC(lkGuest), []string{lkAP1}); err != nil || ok {
		t.Fatalf("Admit on a Ban network = %v, %v; want nothing", ok, err)
	}
	if r.box.WiFiWrites() != writes {
		t.Error("the box was written")
	}
}

// « 1 » on a reserved Wi-Fi takes the device off the allow list; the relay
// itself never, and a relay or an Owner phone it knows stays there (#106).
func TestWiFiLock_RelayWithdraws(t *testing.T) {
	r, relay := relayRig(t)
	ctx := context.Background()
	r.close(t)
	if ok, err := relay.Withdraw(ctx, r.in, domain.MustMAC(lkLaptop)); err != nil || !ok {
		t.Fatalf("Withdraw = %v, %v", ok, err)
	}
	r.wantAdmitted(t, map[string]bool{lkLaptop: false, lkPhone: true, lkRelay: true, lkTablet: true})
	var lock *domain.SelfLockoutError
	if _, err := relay.Withdraw(ctx, r.in, domain.MustMAC(lkRelay)); !errors.As(err, &lock) {
		t.Fatalf("the relay withdrew itself: %v", err)
	}
	knows := relayLock(t, r, fixedSelf{lkRelayIP}).WithHousehold(lkHousehold{owners: []domain.MAC{domain.MustMAC(lkOwner)}})
	if ok, err := knows.Withdraw(ctx, r.in, domain.MustMAC(lkOwner)); err != nil || ok {
		t.Fatalf("an Owner phone withdrawn: %v, %v", ok, err)
	}
	r.wantAdmitted(t, map[string]bool{lkRelay: true, lkOwner: true})
	r.noHazard(t)
}

// The re-close puts the relay in the list when the owner's phone did not
// know it, rather than shut the household's remote access out; a relay that
// cannot find itself on the box closes nothing.
func TestWiFiLock_RelayClosesAgainWithItselfIn(t *testing.T) {
	r := newLockRig(t)
	r.household = lkHousehold{} // the owner's phone never learnt the relay's address
	r.uc = r.build()
	r.box.Join(mockrouter.Station{MAC: lkRelay, IP: lkRelayIP, AP: lkAP1})
	ctx := context.Background()
	r.close(t)
	if _, err := r.uc.OpenWindow(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	// The close dropped the relay's phone off the Wi-Fi (W3); it is back on
	// it during the window.
	r.box.Join(mockrouter.Station{MAC: lkRelay, IP: lkRelayIP, AP: lkAP1})

	lost := relayLock(t, r, fixedSelf{"192.168.1.200"})
	var lock *domain.SelfLockoutError
	if _, err := lost.EndWindowOn(ctx, r.in, []string{lkAP1, lkAP5}); !errors.As(err, &lock) {
		t.Fatalf("a relay that cannot find itself = %v, want a self-lockout refusal", err)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Disabled", "Disabled"}) {
		t.Fatalf("modes = %v, want the window left open", got)
	}

	relay := relayLock(t, r, fixedSelf{lkRelayIP})
	if closed, err := relay.EndWindowOn(ctx, r.in, []string{lkAP1, lkAP5}); err != nil || !closed {
		t.Fatalf("EndWindowOn = %v, %v", closed, err)
	}
	r.wantAdmitted(t, map[string]bool{lkRelay: true, lkPhone: true, lkLaptop: true, lkGuest: false})
	// Already closed (« Refermer maintenant » came first): nothing to do.
	writes := r.box.WiFiWrites()
	if closed, err := relay.EndWindowOn(ctx, r.in, []string{lkAP1, lkAP5}); err != nil || closed {
		t.Fatalf("EndWindowOn again = %v, %v", closed, err)
	}
	if r.box.WiFiWrites() != writes {
		t.Error("closing a closed Wi-Fi wrote the box")
	}
	r.noHazard(t)
}
