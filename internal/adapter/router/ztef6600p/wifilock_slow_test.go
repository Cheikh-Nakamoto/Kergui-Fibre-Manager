package ztef6600p

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// A slow box (#160). On the real F6600P each rule takes about 1.5 s, and the
// app's core cut every call at 30 s: 40 devices on one network stopped after
// about 15 rules, and the return to the previous state ran on the same,
// expired deadline. These tests keep the same ratio, scaled down a hundred
// times (15 ms a write, a caller's deadline of 300 ms), so they run in
// seconds; KERGUI_SLOW_BOX=1 runs the real one (1.5 s, 30 s) and logs the
// times.

// slowScale is the box's time per write and the caller's deadline.
func slowScale() (perWrite, deadline time.Duration) {
	if os.Getenv("KERGUI_SLOW_BOX") != "" {
		return 1500 * time.Millisecond, 30 * time.Second
	}
	return 15 * time.Millisecond, 300 * time.Millisecond
}

// householdMACs are n devices, this phone and the relay first.
func householdMACs(n int) []string {
	macs := []string{phone, relay}
	for i := 0; len(macs) < n; i++ {
		macs = append(macs, fmt.Sprintf("02:aa:bb:00:07:%02x", i))
	}
	return macs
}

// slowBox is a box open with nothing listed, each Wi-Fi write taking
// perWrite, the real 64-rule table.
func slowBox(perWrite time.Duration) *mockrouter.F6600P {
	box := mockrouter.NewF6600P("admin", "admin")
	box.SetRuleLimits(0, mockrouter.F6600PWiFiRuleLimit)
	box.SetWiFiWriteDelay(perWrite)
	box.Join(mockrouter.Station{MAC: phone, AP: ap1})
	return box
}

// TestApplyWiFiLock_SlowBoxFinishes: 40 devices on one network, then on two
// (80 rules: two minutes on the real box), finish although the caller's
// deadline is long past: the reservation has a bound of its own, counted
// from its writes.
func TestApplyWiFiLock_SlowBoxFinishes(t *testing.T) {
	perWrite, deadline := slowScale()
	for _, aps := range [][]string{{ap1}, {ap1, ap5}} {
		t.Run(fmt.Sprintf("%d network(s)", len(aps)), func(t *testing.T) {
			macs := householdMACs(40)
			if len(aps) == 2 {
				macs = householdMACs(32) // 64 rules: the whole table
			}
			box := slowBox(perWrite)
			base, _ := wiredBox(t, box)
			gw := gatewayAt(t, base, port.RouterOptions{})
			ctx, cancel := context.WithTimeout(context.Background(), deadline)
			defer cancel()
			start := time.Now()
			if err := gw.ApplyWiFiLock(ctx, closeTo(aps, macs...)); err != nil {
				t.Fatalf("ApplyWiFiLock: %v", err)
			}
			took := time.Since(start)
			t.Logf("%d devices on %d network(s): %d writes in %v (%v a write)", len(macs), len(aps), box.WiFiWrites(), took.Round(time.Millisecond), perWrite)
			if took < deadline {
				t.Fatalf("took %v, under the caller's deadline %v: the test proves nothing", took, deadline)
			}
			want := slices.Clone(macs)
			slices.Sort(want)
			for _, ap := range aps {
				if box.WiFiPolicy(ap) != domain.WiFiModeAllow || !slices.Equal(listed(box, ap), want) {
					t.Errorf("%s = %s with %d devices, want Allow with %d", ap, box.WiFiPolicy(ap), len(listed(box, ap)), len(want))
				}
			}
			noHazards(t, box)
		})
	}
}

// TestApplyWiFiLock_SlowBoxFinishesLists: 40 devices on two networks, lists
// per network (#160): 80 rules would not fit, the lists hold 52.
func TestApplyWiFiLock_SlowBoxFinishesLists(t *testing.T) {
	perWrite, deadline := slowScale()
	macs := householdMACs(40)
	box := slowBox(perWrite)
	base, _ := wiredBox(t, box)
	gw := gatewayAt(t, base, port.RouterOptions{})
	target := domain.WiFiLockTarget{APs: []string{ap1, ap5}, Mode: domain.WiFiModeAllow, Lists: map[string][]domain.MAC{}}
	for _, m := range macs {
		target.Lists[ap1] = append(target.Lists[ap1], mustMACv(m))
	}
	for _, m := range macs[:12] {
		target.Lists[ap5] = append(target.Lists[ap5], mustMACv(m))
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	start := time.Now()
	if err := gw.ApplyWiFiLock(ctx, target); err != nil {
		t.Fatalf("ApplyWiFiLock: %v", err)
	}
	t.Logf("40 devices, lists of 40 and 12 on two networks: %d writes in %v", box.WiFiWrites(), time.Since(start).Round(time.Millisecond))
	if got := len(listed(box, ap1)); got != 40 {
		t.Errorf("AP1 lists %d devices, want 40", got)
	}
	if got := len(listed(box, ap5)); got != 12 {
		t.Errorf("AP5 lists %d devices, want 12", got)
	}
	noHazards(t, box)
}

// TestApplyWiFiLock_CutMidwayIsUndone: the run is cut in the middle (the
// caller gives up, its context cancelled after a few rules). The return to
// the previous state runs on a bound of its own, not the cancelled one, and
// the box read back is the snapshot; the error says it is.
func TestApplyWiFiLock_CutMidwayIsUndone(t *testing.T) {
	perWrite, _ := slowScale()
	if perWrite > 100*time.Millisecond {
		perWrite = 15 * time.Millisecond // the cut is the point, not the time
	}
	for _, from := range []struct {
		name string
		box  func() *mockrouter.F6600P
	}{
		{"open, nothing listed", func() *mockrouter.F6600P { return slowBox(perWrite) }},
		{"open with refusals", func() *mockrouter.F6600P { b := banBox(); b.SetWiFiWriteDelay(perWrite); return b }},
	} {
		t.Run(from.name, func(t *testing.T) {
			box := from.box()
			before := stateOf(box)
			base, wire := wiredBox(t, box)
			gw := gatewayAt(t, base, port.RouterOptions{})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wire.after = func(n int) {
				if n == 15 {
					cancel()
				}
			}
			err := gw.ApplyWiFiLock(ctx, closeTo([]string{ap1, ap5}, householdMACs(20)...))
			if !errors.Is(err, domain.ErrWiFiLockUndone) || errors.Is(err, domain.ErrWiFiLockNotUndone) {
				t.Fatalf("ApplyWiFiLock = %v, want ErrWiFiLockUndone", err)
			}
			if after := stateOf(box); !sameState(after, before) {
				t.Errorf("box not back to the snapshot:\n got %v\nwant %v", after, before)
			}
			noHazards(t, box)
		})
	}
}

// TestApplyWiFiLock_DeadlineDoesNotStopTheReturn: the box refuses a write
// after the caller's deadline is over: the return still runs, and the box is
// as before. Before #160 it ran on the expired deadline and failed at once,
// leaving the rules written.
func TestApplyWiFiLock_DeadlineDoesNotStopTheReturn(t *testing.T) {
	perWrite, deadline := 15*time.Millisecond, 300*time.Millisecond
	box := slowBox(perWrite)
	before := stateOf(box)
	box.FailWiFiWrite(30) // after 450 ms: the caller's deadline is over
	base, _ := wiredBox(t, box)
	gw := gatewayAt(t, base, port.RouterOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()
	err := gw.ApplyWiFiLock(ctx, closeTo([]string{ap1}, householdMACs(40)...))
	if !errors.Is(err, domain.ErrWiFiLockUndone) {
		t.Fatalf("ApplyWiFiLock = %v, want ErrWiFiLockUndone", err)
	}
	if after := stateOf(box); !sameState(after, before) {
		t.Errorf("%d rules left: box not back to the snapshot:\n got %v\nwant %v", box.WiFiRuleCount(), after, before)
	}
}

// TestApplyWiFiLock_ReturnFailsSaysSo: the box stops answering forms in the
// middle, the return fails too: the error says the box is not as before.
func TestApplyWiFiLock_ReturnFailsSaysSo(t *testing.T) {
	box := slowBox(0)
	base, wire := wiredBox(t, box)
	gw := gatewayAt(t, base, port.RouterOptions{})
	wire.after = func(n int) {
		if n == 5 {
			box.FailWiFiWrite(1)
		}
		if n > 5 {
			box.FailWiFiWrite(1) // every write from now on
		}
	}
	err := gw.ApplyWiFiLock(context.Background(), closeTo([]string{ap1}, householdMACs(10)...))
	if !errors.Is(err, domain.ErrWiFiLockNotUndone) {
		t.Fatalf("ApplyWiFiLock = %v, want ErrWiFiLockNotUndone", err)
	}
}

// TestApplyWiFiLock_ListsPerNetwork (#160): each network gets its own list,
// and the room is counted in rules, every box of every network.
func TestApplyWiFiLock_ListsPerNetwork(t *testing.T) {
	box := banBox()
	base, wire := wiredBox(t, box)
	gw := gatewayAt(t, base, port.RouterOptions{})
	target := domain.WiFiLockTarget{APs: []string{ap1, ap5}, Mode: domain.WiFiModeAllow, Lists: map[string][]domain.MAC{
		ap1: {mustMACv(phone), mustMACv(relay), mustMACv(laptop)},
		ap5: {mustMACv(phone), mustMACv(relay)},
	}}
	if err := gw.ApplyWiFiLock(context.Background(), target); err != nil {
		t.Fatalf("ApplyWiFiLock: %v", err)
	}
	if got := listed(box, ap1); !slices.Equal(got, []string{phone, relay, laptop}) {
		t.Errorf("AP1 lists %v", got)
	}
	if got := listed(box, ap5); !slices.Equal(got, []string{phone, relay}) {
		t.Errorf("AP5 lists %v", got)
	}
	noHazards(t, box)

	// The laptop on AP5 too: one rule written, nothing else.
	wire.writes = nil
	target.Lists[ap5] = append(target.Lists[ap5], mustMACv(laptop))
	if err := gw.ApplyWiFiLock(context.Background(), target); err != nil {
		t.Fatalf("ApplyWiFiLock: %v", err)
	}
	if !slices.Equal(wire.writes, []string{wlanRuleTag + " Apply"}) {
		t.Errorf("adding one device to one network wrote %v, want its one rule", wire.writes)
	}
	// And off again: one delete.
	wire.writes = nil
	target.Lists[ap5] = target.Lists[ap5][:2]
	if err := gw.ApplyWiFiLock(context.Background(), target); err != nil {
		t.Fatalf("ApplyWiFiLock: %v", err)
	}
	if !slices.Equal(wire.writes, []string{wlanRuleTag + " Delete"}) {
		t.Errorf("taking one device off one network wrote %v, want its one rule", wire.writes)
	}
	noHazards(t, box)
}

// TestApplyWiFiLock_ListsTooBigWriteNothing: lists that need more rules than
// the table has free write nothing, and say so in rules.
func TestApplyWiFiLock_ListsTooBigWriteNothing(t *testing.T) {
	box := mockrouter.NewF6600P("admin", "admin")
	for i := 0; i < 30; i++ { // 30 rules on a network that stays open: 34 free
		m := fmt.Sprintf("02:aa:bb:00:05:%02x", i)
		box.AddWiFiRule(m, ap2, wlanRuleName(mustMACv(m), ap2))
	}
	base, _ := wiredBox(t, box)
	gw := gatewayAt(t, base, port.RouterOptions{})
	target := domain.WiFiLockTarget{APs: []string{ap1, ap5}, Mode: domain.WiFiModeAllow, Lists: map[string][]domain.MAC{}}
	for _, m := range householdMACs(20) {
		target.Lists[ap1] = append(target.Lists[ap1], mustMACv(m))
	}
	for _, m := range householdMACs(15) {
		target.Lists[ap5] = append(target.Lists[ap5], mustMACv(m))
	}
	err := gw.ApplyWiFiLock(context.Background(), target)
	var full *domain.AccessListFullError
	if !errors.As(err, &full) || full.Limit != 34 || full.Used != 35 {
		t.Fatalf("ApplyWiFiLock = %v, want 35 rules for 34 free", err)
	}
	if box.WiFiWrites() != 0 {
		t.Errorf("%d Wi-Fi writes before refusing", box.WiFiWrites())
	}
}
