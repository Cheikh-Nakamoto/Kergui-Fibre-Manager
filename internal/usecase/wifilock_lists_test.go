package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
)

// The reserved Wi-Fi network by network, and a reservation that takes long
// or fails midway (#160), on the F6600P mock.

// listed are the devices the box lists on ap, sorted.
func (r *lockRig) listed(ap string) []string {
	var out []string
	for _, rule := range r.box.WiFiRules() {
		if rule.AP == ap {
			out = append(out, domain.MustMAC(rule.MAC).String())
		}
	}
	slices.Sort(out)
	return out
}

func macs(ss ...string) []domain.MAC {
	out := make([]domain.MAC, 0, len(ss))
	for _, s := range ss {
		out = append(out, domain.MustMAC(s))
	}
	return out
}

func sorted(ss ...string) []string {
	out := slices.Clone(ss)
	slices.Sort(out)
	return out
}

// seenOn is a NetworkHistory: by MAC, the networks each device was seen on.
type seenOn map[string][]string

func (h seenOn) SeenNetworks(context.Context, string) (map[string][]string, error) { return h, nil }

// Two networks, two lists: each network lists its own devices, plus this
// phone, the relay and the Owner phone, which a list without them gets all
// the same. The lists are kept.
func TestWiFiLock_CloseWithListsPerNetwork(t *testing.T) {
	r := newLockRig(t)
	in := usecase.WiFiCloseInput{MACFilterInput: r.in, Allow: map[string][]domain.MAC{
		lkAP1: macs(lkLaptop),          // no phone, no relay
		lkAP5: macs(lkPhone, lkTablet), // no relay
	}}
	p, err := r.uc.Close(context.Background(), in)
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	always := []string{lkPhone, lkRelay, lkOwner}
	if got, want := r.listed(lkAP1), sorted(append(always, lkLaptop)...); !slices.Equal(got, want) {
		t.Errorf("AP1 lists %v, want %v", got, want)
	}
	if got, want := r.listed(lkAP5), sorted(append(always, lkTablet)...); !slices.Equal(got, want) {
		t.Errorf("AP5 lists %v, want %v", got, want)
	}
	if !p.PerNetwork || p.Rules != 8 {
		t.Errorf("preview: per network %v, %d rules; want true, 8", p.PerNetwork, p.Rules)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Allow", "Allow"}) {
		t.Fatalf("modes = %v", got)
	}
	kept := r.intent(t).Lists
	if got := macStrings(kept[lkAP1]); !slices.Equal(got, sorted(append(always, lkLaptop)...)) {
		t.Errorf("kept list of AP1 = %v", got)
	}
	r.noHazard(t)
}

// Without a list in the request, as before: every approved device on every
// reserved network, and no list kept.
func TestWiFiLock_CloseWithoutListsKeepsTheOldWay(t *testing.T) {
	r := newLockRig(t)
	p := r.close(t)
	want := sorted(lkPhone, lkRelay, lkOwner, lkLaptop, lkTablet)
	for _, ap := range []string{lkAP1, lkAP5} {
		if got := r.listed(ap); !slices.Equal(got, want) {
			t.Errorf("%s lists %v, want %v", ap, got, want)
		}
	}
	if p.PerNetwork || r.intent(t).Lists != nil {
		t.Errorf("per network %v, kept lists %v: want neither", p.PerNetwork, r.intent(t).Lists)
	}
}

// Authorising a device on one reserved network writes its one rule, and
// « À vérifier » takes its one rule off; « Le refermer » (a close without a
// list, after an opening) gives back exactly the lists kept.
func TestWiFiLock_ListsKeptAndChangedOneRuleAtATime(t *testing.T) {
	r := newLockRig(t)
	ctx := context.Background()
	in := usecase.WiFiCloseInput{MACFilterInput: r.in, Allow: map[string][]domain.MAC{
		lkAP1: macs(lkLaptop),
		lkAP5: macs(lkTablet),
	}}
	if _, err := r.uc.Close(ctx, in); err != nil {
		t.Fatal(err)
	}
	r.approve(lkLaptop, lkTablet, lkGuest)
	before := r.box.WiFiWrites()
	if err := r.uc.SetTrust(ctx, usecase.WiFiTrustInput{MACFilterInput: r.in, MAC: domain.MustMAC(lkGuest),
		To: domain.TrustAuthorised, APs: []string{lkAP5}}); err != nil {
		t.Fatal(err)
	}
	if n := r.box.WiFiWrites() - before; n != 1 {
		t.Errorf("authorising on one network: %d writes, want its one rule", n)
	}
	if !r.box.Admits(lkAP5, lkGuest) || r.box.Admits(lkAP1, lkGuest) {
		t.Errorf("guest admitted on AP5 %v, on AP1 %v; want AP5 only", r.box.Admits(lkAP5, lkGuest), r.box.Admits(lkAP1, lkGuest))
	}
	r.approve(lkLaptop, lkTablet)
	before = r.box.WiFiWrites()
	if err := r.trust(t, lkGuest, domain.TrustToCheck, false); err != nil {
		t.Fatal(err)
	}
	if n := r.box.WiFiWrites() - before; n != 1 {
		t.Errorf("« À vérifier »: %d writes, want its one rule", n)
	}
	if r.box.Admits(lkAP5, lkGuest) {
		t.Error("the guest is still admitted")
	}
	wantAP1, wantAP5 := r.listed(lkAP1), r.listed(lkAP5)

	// Opened, a new device approved meanwhile, then « Le refermer ».
	if _, err := r.uc.Open(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	r.approve(lkLaptop, lkTablet, lkGuest)
	if _, err := r.uc.Close(ctx, usecase.WiFiCloseInput{MACFilterInput: r.in}); err != nil {
		t.Fatal(err)
	}
	if got := r.listed(lkAP1); !slices.Equal(got, wantAP1) {
		t.Errorf("AP1 after « Le refermer » = %v, want the kept %v", got, wantAP1)
	}
	if got := r.listed(lkAP5); !slices.Equal(got, wantAP5) {
		t.Errorf("AP5 after « Le refermer » = %v, want the kept %v", got, wantAP5)
	}
	r.noHazard(t)
}

// A reservation reserved the old way, then a device authorised on one
// network: from then on the lists are kept network by network, from what
// the box holds.
func TestWiFiLock_AuthoriseOnOneNetworkOfAnOldReservation(t *testing.T) {
	r := newLockRig(t)
	r.close(t)
	r.approve(lkLaptop, lkTablet, lkGuest)
	before := r.box.WiFiWrites()
	if err := r.uc.SetTrust(context.Background(), usecase.WiFiTrustInput{MACFilterInput: r.in, MAC: domain.MustMAC(lkGuest),
		To: domain.TrustAuthorised, APs: []string{lkAP1}}); err != nil {
		t.Fatal(err)
	}
	if n := r.box.WiFiWrites() - before; n != 1 {
		t.Errorf("%d writes, want one", n)
	}
	if !r.box.Admits(lkAP1, lkGuest) || r.box.Admits(lkAP5, lkGuest) {
		t.Error("want the guest on AP1 only")
	}
	if r.intent(t).Lists == nil {
		t.Error("no list kept")
	}
}

// Lists that need more rules than the table has free: nothing is written,
// and the error counts rules.
func TestWiFiLock_ListsTooBigWriteNothing(t *testing.T) {
	r := newLockRig(t)
	r.box.SetRuleLimits(0, mockrouter.F6600PWiFiRuleLimit)
	for i := range 58 { // 6 rules free on the two networks
		r.box.AddWiFiRule(fmt.Sprintf("02:00:00:00:01:%02x", i), lkAP2, fmt.Sprintf("voisin %d", i))
	}
	writes := r.box.WiFiWrites()
	in := usecase.WiFiCloseInput{MACFilterInput: r.in, Allow: map[string][]domain.MAC{
		lkAP1: macs(lkLaptop), // 4 with the ones always in it
		lkAP5: macs(),         // 3
	}}
	p, err := r.uc.Preview(context.Background(), in)
	if err != nil || p.Full == nil || p.Full.Limit != 6 || p.Full.Used != 7 || p.Slots != 6 || p.Rules != 7 {
		t.Fatalf("preview = full %+v, slots %d, rules %d, %v; want 7 rules for 6 free", p.Full, p.Slots, p.Rules, err)
	}
	_, err = r.uc.Close(context.Background(), in)
	var full *domain.AccessListFullError
	if !errors.As(err, &full) || full.Limit != 6 || full.Used != 7 {
		t.Fatalf("Close = %v, want 7 rules for 6 free", err)
	}
	if r.box.WiFiWrites() != writes || r.intent(t).Closed {
		t.Fatal("a reservation that does not fit wrote to the box or was recorded")
	}
}

// The preview offers, on each network, the approved devices, the ones seen
// on it checked by default, and the protected ones always checked.
func TestWiFiLock_PreviewSuggestsTheDevicesSeenOnEachNetwork(t *testing.T) {
	r := newLockRig(t)
	uc := r.build().WithHistory(seenOn{
		lkLaptop: {"MonWiFi-5G"},
		lkTablet: {"MonWiFi-2G", "MonWiFi-5G"},
		lkGuest:  {"MonWiFi-2G"}, // never approved: not offered
	})
	p, err := uc.Preview(context.Background(), usecase.WiFiCloseInput{MACFilterInput: r.in})
	if err != nil {
		t.Fatal(err)
	}
	if got := macStrings(p.Candidates); !slices.Equal(got, sorted(lkPhone, lkRelay, lkOwner, lkLaptop, lkTablet)) {
		t.Errorf("candidates = %v", got)
	}
	if got := macStrings(p.Suggested[lkAP1]); !slices.Equal(got, sorted(lkPhone, lkRelay, lkOwner, lkTablet)) {
		t.Errorf("checked on AP1 = %v", got)
	}
	if got := macStrings(p.Suggested[lkAP5]); !slices.Equal(got, sorted(lkPhone, lkRelay, lkOwner, lkLaptop, lkTablet)) {
		t.Errorf("checked on AP5 = %v", got)
	}
	if !p.SlotsKnown || p.Slots != 64 {
		t.Errorf("slots = %d (%v), want 64", p.Slots, p.SlotsKnown)
	}
}

// A reservation that could neither finish nor be undone (the box stopped
// taking forms midway) says so, and leaves rules; the next try takes them
// off, here on a network that is no longer reserved.
func TestWiFiLock_LeftoversClearedAtTheNextTry(t *testing.T) {
	r := newLockRig(t)
	ctx := context.Background()
	r.box.BreakWiFiWritesAfter(4) // Disabled is already so; four rules, then nothing
	_, err := r.uc.Close(ctx, usecase.WiFiCloseInput{MACFilterInput: r.in})
	if !errors.Is(err, domain.ErrWiFiLockNotUndone) {
		t.Fatalf("Close = %v, want ErrWiFiLockNotUndone", err)
	}
	if r.box.WiFiRuleCount() == 0 {
		t.Fatal("the failed try left nothing: the test proves nothing")
	}
	if r.log.count("la box n'a pas pu être remise comme avant") != 1 {
		t.Errorf("journal: %v", r.log.lines)
	}
	r.box.BreakWiFiWritesAfter(-1)

	// The household now says AP5 is for its visitors, and reserves AP1.
	in := usecase.WiFiCloseInput{MACFilterInput: r.in, VisitorAPs: []string{lkAP5}}
	if _, err := r.uc.Close(ctx, in); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := r.listed(lkAP5); len(got) != 0 {
		t.Errorf("AP5 still lists %v left by the failed try", got)
	}
	if got := r.modes(lkAP1, lkAP5); !slices.Equal(got, []string{"Allow", "Disabled"}) {
		t.Errorf("modes = %v", got)
	}
	if len(r.intent(t).Pending) != 0 {
		t.Error("the failed try is still pending")
	}
	r.noHazard(t)
}

// The same leftovers go at the next read of the state.
func TestWiFiLock_LeftoversClearedAtTheNextRead(t *testing.T) {
	r := newLockRig(t)
	ctx := context.Background()
	r.box.BreakWiFiWritesAfter(3)
	if _, err := r.uc.Close(ctx, usecase.WiFiCloseInput{MACFilterInput: r.in}); !errors.Is(err, domain.ErrWiFiLockNotUndone) {
		t.Fatalf("Close = %v", err)
	}
	r.box.BreakWiFiWritesAfter(-1)
	if _, err := r.uc.Status(ctx, r.in); err != nil {
		t.Fatal(err)
	}
	if n := r.box.WiFiRuleCount(); n != 0 {
		t.Errorf("%d rules left after the read", n)
	}
}

// A failed try the box was put back from says so, and leaves nothing pending.
func TestWiFiLock_UndoneTrySaysTheBoxIsAsBefore(t *testing.T) {
	r := newLockRig(t)
	r.box.FailWiFiWrite(3)
	_, err := r.uc.Close(context.Background(), usecase.WiFiCloseInput{MACFilterInput: r.in})
	if !errors.Is(err, domain.ErrWiFiLockUndone) {
		t.Fatalf("Close = %v, want ErrWiFiLockUndone", err)
	}
	if r.box.WiFiRuleCount() != 0 || len(r.intent(t).Pending) != 0 || r.intent(t).Closed {
		t.Errorf("rules %d, pending %v, closed %v: want the box as before", r.box.WiFiRuleCount(), r.intent(t).Pending, r.intent(t).Closed)
	}
}

// A slow box (1.5 s a rule, here 15 ms) and a caller that gives 30 s (here
// 300 ms): 40 devices on one network, then on two with lists, are reserved,
// and recorded so.
func TestWiFiLock_SlowBoxReservationFinishes(t *testing.T) {
	household := []string{lkLaptop, lkTablet}
	for i := 0; len(household) < 37; i++ { // 40 with the phone, the relay and the Owner phone
		household = append(household, fmt.Sprintf("02:aa:dd:00:00:%02x", i))
	}
	for _, two := range []bool{false, true} {
		t.Run(fmt.Sprintf("two networks %v", two), func(t *testing.T) {
			r := newLockRig(t)
			r.approve(household...)
			r.box.SetWiFiWriteDelay(15 * time.Millisecond)
			in := usecase.WiFiCloseInput{MACFilterInput: r.in, VisitorAPs: []string{lkAP5}}
			if two {
				in = usecase.WiFiCloseInput{MACFilterInput: r.in, Allow: map[string][]domain.MAC{
					lkAP1: macs(household...), lkAP5: macs(household[:10]...),
				}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			start := time.Now()
			p, err := r.uc.Close(ctx, in)
			if err != nil {
				t.Fatalf("Close: %v", err)
			}
			t.Logf("%d rules in %v", p.Rules, time.Since(start).Round(time.Millisecond))
			if len(r.listed(lkAP1)) != 40 || !r.intent(t).Closed {
				t.Errorf("AP1 lists %d, closed %v; want 40, recorded", len(r.listed(lkAP1)), r.intent(t).Closed)
			}
			if two && len(r.listed(lkAP5)) != 13 {
				t.Errorf("AP5 lists %d, want 13", len(r.listed(lkAP5)))
			}
		})
	}
}

// Through the relay: its core keeps none of the household's approvals, so
// it reserves only with the lists the owner signed, and never builds them.
func TestWiFiLock_ARelayReservesOnlyWithTheOwnersLists(t *testing.T) {
	r := newLockRig(t)
	relay := usecase.NewWiFiLock(r.factory, r.vault, r.disco, r.store, r.clock, r.log).WithSelf(r.self)
	if _, err := relay.Close(context.Background(), usecase.WiFiCloseInput{MACFilterInput: r.in}); !errors.Is(err, usecase.ErrNoApprovals) {
		t.Fatalf("Close without lists = %v, want ErrNoApprovals", err)
	}
	in := usecase.WiFiCloseInput{MACFilterInput: r.in, Allow: map[string][]domain.MAC{
		lkAP1: macs(lkLaptop, lkRelay), lkAP5: macs(lkRelay),
	}}
	if _, err := relay.Close(context.Background(), in); err != nil {
		t.Fatalf("Close with the owner's lists: %v", err)
	}
	if got := r.listed(lkAP1); !slices.Equal(got, sorted(lkPhone, lkRelay, lkLaptop)) {
		t.Errorf("AP1 lists %v", got)
	}
	if got := r.listed(lkAP5); !slices.Equal(got, sorted(lkPhone, lkRelay)) {
		t.Errorf("AP5 lists %v", got)
	}
}
