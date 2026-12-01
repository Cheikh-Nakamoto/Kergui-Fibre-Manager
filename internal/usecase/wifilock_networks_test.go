package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
)

// The reserved Wi-Fi on the networks the household ticks (#167), on the
// F6600P mock: a network it did not tick is never written, neither its rules
// nor its mode, by the reservation, its return to the previous state, the
// add window, « Le refermer » or the reopening.

// otherNetwork is network A's state as the box has it: its mode, its rules
// and how many writes changed it.
type otherNetwork struct {
	mode    string
	rules   []string
	touches int
}

func (r *lockRig) network(ap string) otherNetwork {
	return otherNetwork{mode: r.box.WiFiPolicy(ap), rules: r.listed(ap), touches: r.box.WiFiTouches(ap)}
}

// untouched fails when ap is no more what it was.
func (r *lockRig) untouched(t *testing.T, ap string, was otherNetwork, when string) {
	t.Helper()
	now := r.network(ap)
	if now.mode != was.mode || !slices.Equal(now.rules, was.rules) || now.touches != was.touches {
		t.Fatalf("%s: %s is %+v, want it untouched %+v", when, ap, now, was)
	}
}

// networkA is AP1 holding a Wi-Fi refusal (Ban), the household's own state
// that reserving AP5 alone must leave as it is.
func networkA(r *lockRig) {
	r.box.AddWiFiRule(lkDenied, lkAP1, lkDenied+" AP1")
	r.box.SetWiFiPolicy(lkAP1, "Ban")
}

// Reserving network B alone: B lists its devices in Allow, A stays exactly
// as it was, and the choice is kept. The add window, « Refermer
// maintenant », the reopening and « Le refermer » (a close without
// networks) touch B only.
func TestWiFiLock_ReserveOneNetworkLeavesTheOtherAlone(t *testing.T) {
	r := newLockRig(t)
	ctx := context.Background()
	networkA(r)
	was := r.network(lkAP1)

	in := usecase.WiFiCloseInput{MACFilterInput: r.in, Networks: []string{lkAP5},
		Allow: map[string][]domain.MAC{lkAP5: macs(lkLaptop)}}
	p, err := r.uc.Preview(ctx, in)
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if !slices.Equal(p.Networks, []string{lkAP5}) || !slices.Equal(p.ClosedAPs, []string{lkAP1, lkAP5}) {
		t.Fatalf("preview networks %v of %v, want AP5 of AP1, AP5", p.Networks, p.ClosedAPs)
	}
	if p.Rules != 4 || len(p.Lists) != 1 {
		t.Errorf("preview: %d rules, lists %v; want the 4 rules of AP5 only", p.Rules, p.Lists)
	}
	if len(p.Suggested[lkAP1]) == 0 {
		t.Error("the preview offers nothing on AP1: the screen could not tick it")
	}
	r.untouched(t, lkAP1, was, "preview")

	if _, err := r.uc.Close(ctx, in); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Ban", "Allow"}) {
		t.Fatalf("modes = %v, want Ban (as it was), Allow", got)
	}
	if got, want := r.listed(lkAP5), sorted(lkPhone, lkRelay, lkOwner, lkLaptop); !slices.Equal(got, want) {
		t.Errorf("AP5 lists %v, want %v", got, want)
	}
	r.untouched(t, lkAP1, was, "reserved")
	intent := r.intent(t)
	if !slices.Equal(intent.Networks, []string{lkAP5}) || !slices.Equal(intent.ClosedAPs(), []string{lkAP5}) {
		t.Fatalf("kept networks %v (closed %v), want AP5", intent.Networks, intent.ClosedAPs())
	}
	if _, ok := intent.Lists[lkAP1]; ok {
		t.Errorf("a list kept for AP1: %v", intent.Lists)
	}
	st, err := r.uc.Status(ctx, r.in)
	if err != nil {
		t.Fatal(err)
	}
	if st.State != usecase.WiFiStateClosed || !slices.Equal(st.Networks, []string{lkAP5}) {
		t.Errorf("status %s on %v, want closed on AP5", st.State, st.Networks)
	}

	if _, err := r.uc.OpenWindow(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	if got := r.modes(lkAP5); got[0] != "Disabled" {
		t.Errorf("AP5 in %s during the window", got[0])
	}
	if err := r.uc.CloseWindow(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	r.untouched(t, lkAP1, was, "add window")

	if _, err := r.uc.Open(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	r.runBackground()
	if got := r.modes(lkAP5); got[0] == "Allow" {
		t.Error("AP5 still reserved after the reopening")
	}
	r.untouched(t, lkAP1, was, "reopened")

	// « Le refermer »: the household's last choice, AP5 alone.
	if _, err := r.uc.Close(ctx, usecase.WiFiCloseInput{MACFilterInput: r.in}); err != nil {
		t.Fatalf("Close again: %v", err)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Ban", "Allow"}) {
		t.Errorf("modes = %v after « Le refermer », want AP5 alone reserved", got)
	}
	r.untouched(t, lkAP1, was, "reserved again")
	r.noHazard(t)
}

// A reservation of B that fails midway goes back to the previous state on B
// alone: A is never written, neither forward nor back.
func TestWiFiLock_ReserveOneNetworkUndoneOnItsOwn(t *testing.T) {
	r := newLockRig(t)
	networkA(r)
	was := r.network(lkAP1)
	before := r.listed(lkAP5)
	r.box.FailWiFiWrite(3)
	_, err := r.uc.Close(context.Background(), usecase.WiFiCloseInput{MACFilterInput: r.in, Networks: []string{lkAP5}})
	if !errors.Is(err, domain.ErrWiFiLockUndone) {
		t.Fatalf("Close = %v, want ErrWiFiLockUndone", err)
	}
	r.untouched(t, lkAP1, was, "undone")
	if got := r.listed(lkAP5); !slices.Equal(got, before) || r.box.WiFiPolicy(lkAP5) != "Disabled" {
		t.Errorf("AP5 is %s with %v, want Disabled with %v", r.box.WiFiPolicy(lkAP5), got, before)
	}
	if i := r.intent(t); i.Closed || len(i.Pending) != 0 {
		t.Errorf("intent closed %v, pending %v: want neither", i.Closed, i.Pending)
	}
	r.noHazard(t)
}

// No network ticked: nothing to reserve, nothing written.
func TestWiFiLock_ReserveNoNetworkWritesNothing(t *testing.T) {
	r := newLockRig(t)
	_, err := r.uc.Close(context.Background(), usecase.WiFiCloseInput{MACFilterInput: r.in, Networks: []string{}})
	if !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("Close = %v, want ErrInvalidInput", err)
	}
	if n := r.box.WiFiWrites(); n != 0 {
		t.Errorf("%d writes", n)
	}
}

// Without networks in the request and none kept, every household network,
// as before.
func TestWiFiLock_ReserveWithoutNetworksTakesThemAll(t *testing.T) {
	r := newLockRig(t)
	p := r.close(t)
	if !slices.Equal(p.Networks, []string{lkAP1, lkAP5}) {
		t.Errorf("networks %v, want both", p.Networks)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Allow", "Allow"}) {
		t.Errorf("modes = %v", got)
	}
	if n := r.intent(t).Networks; n != nil {
		t.Errorf("kept networks %v, want none (every one)", n)
	}
}

// Through the relay (#167): the wish the owner signed names the network
// ticked, so the relay tells an opening of that network only, and « Le
// refermer » from WhatsApp puts it alone back to Allow; A is never written.
func TestWiFiLock_RelayWatchesAndReservesTheTickedNetworkOnly(t *testing.T) {
	r, relay := relayRig(t)
	ctx := context.Background()
	if _, err := r.uc.Close(ctx, usecase.WiFiCloseInput{MACFilterInput: r.in, Networks: []string{lkAP5}}); err != nil {
		t.Fatal(err)
	}
	if changed, err := relay.AdoptIntent(ctx, r.in.BaseURL, r.intent(t)); err != nil || !changed {
		t.Fatalf("AdoptIntent = %v, %v", changed, err)
	}
	if tick, err := relay.Tick(ctx, r.in); err != nil || tick.FoundOpen {
		t.Fatalf("relay tick on AP5 reserved, AP1 open as chosen = %+v, %v; want nothing to tell", tick, err)
	}
	r.clock.advance(time.Hour)
	r.box.SetWiFiPolicy(lkAP5, "Disabled") // opened on the box's page
	if tick, err := relay.Tick(ctx, r.in); err != nil || !tick.FoundOpen {
		t.Fatalf("relay tick on AP5 opened = %+v, %v; want told", tick, err)
	}
	was := r.network(lkAP1)
	if done, err := relay.ReserveAgain(ctx, r.in); err != nil || !done {
		t.Fatalf("« Le refermer » = %v, %v", done, err)
	}
	if got := r.modes(lkAP5); got[0] != "Allow" {
		t.Errorf("AP5 in %s", got[0])
	}
	r.untouched(t, lkAP1, was, "« Le refermer » through the relay")
	r.noHazard(t)
}
