package ztef6600p

import (
	"context"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// The short page cache (#154), against the mock box on a fake clock: two
// reads of the same page this close are one, a write drops every page and
// reads the box itself, and nothing read before a write is shown after it.

const (
	clientsPage   = "wlan_client_stat_lua.lua"
	macFilterPage = "firewall_macfilterv3_lua.lua"
	ssidTag       = wlanSSIDTag
)

type fakeNow struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeNow) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeNow) add(d time.Duration) {
	f.mu.Lock()
	f.t = f.t.Add(d)
	f.mu.Unlock()
}

// cachedGateway is a gateway logged in to box with a 4 s page cache on clk.
func cachedGateway(t *testing.T, box *mockrouter.F6600P, clk *fakeNow) *Gateway {
	t.Helper()
	srv := httptest.NewServer(box.Handler())
	t.Cleanup(srv.Close)
	gw := gatewayAt(t, srv.URL, port.RouterOptions{PageCache: 4 * time.Second, Now: clk.now})
	box.ResetCounts()
	return gw
}

func newClock() *fakeNow { return &fakeNow{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)} }

func TestPageCache_TwoReadsOfAPageAreOne(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	if _, err := gw.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	clk.add(2 * time.Second)
	if _, err := gw.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	// The usage counters and the blocked list are the same two pages.
	if _, err := gw.TrafficCounters(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.AccessRules(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{clientsPage, macFilterPage} {
		if n := box.PageReads(tag); n != 1 {
			t.Errorf("%s read %d times, want 1", tag, n)
		}
	}
}

func TestPageCache_WiFiReadsShareTheRuleTable(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	blocked, err := gw.WiFiBlockedMACs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gw.WiFiLockBox(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.WiFiRules(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{wlanPolicyTag, wlanRuleTag, wlanStatusTag} {
		if n := box.PageReads(tag); n != 1 {
			t.Errorf("%s read %d times, want 1", tag, n)
		}
	}
	// The same answer as from the box.
	again, err := gw.WiFiBlockedMACs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(blocked, again, domain.MAC.Equal) || len(blocked) == 0 {
		t.Fatalf("from the cache %v, from the box %v", again, blocked)
	}
}

func TestPageCache_SSIDsFromTheCacheKeepTheirSecrets(t *testing.T) {
	box, clk := mockrouter.NewF6600P("admin", "admin"), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	first, err := gw.WiFiSSIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := gw.WiFiSSIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := box.PageReads(ssidTag); n != 1 {
		t.Fatalf("SSID page read %d times, want 1", n)
	}
	if len(first) == 0 || !slices.EqualFunc(first, second, func(a, b domain.WiFiSSID) bool {
		return a.ID == b.ID && a.Name == b.Name && a.Hidden == b.Hidden && a.Security == b.Security && a.Enabled == b.Enabled
	}) {
		t.Fatalf("from the cache %+v, from the box %+v", second, first)
	}
}

func TestPageCache_APageOlderThanItsTimeIsReadAgain(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	if _, err := gw.AccessRules(ctx); err != nil {
		t.Fatal(err)
	}
	// A device joins behind the cache: seen once the page is too old.
	box.AddFirewallRule("02:aa:bb:00:09:09", "Voisin")
	clk.add(4 * time.Second)
	rules, err := gw.AccessRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n := box.PageReads(macFilterPage); n != 2 {
		t.Fatalf("MAC filter read %d times, want 2", n)
	}
	if !hasRule(rules, "02:aa:bb:00:09:09") {
		t.Fatalf("a page 4 s old served: %v", rules)
	}
}

func TestPageCache_AWriteReadsTheBoxAndDropsEveryPage(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	if _, err := gw.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.WiFiBlockedMACs(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.WiFiSSIDs(ctx); err != nil {
		t.Fatal(err)
	}
	// The household adds a refusal from the box's own page, behind the
	// cache: the write must start from the box, not from the cache.
	box.AddWiFiRule("02:aa:bb:00:09:01", ap1, "Leur règle")
	before := box.PageReads(wlanRuleTag)
	if err := gw.WiFiBlock(ctx, mustMACv(stranger)); err != nil {
		t.Fatal(err)
	}
	if box.PageReads(wlanRuleTag) == before {
		t.Fatal("the write read the Wi-Fi rules from the cache")
	}

	// After the write, every page comes from the box again: the firewall
	// one too, though the write did not touch it.
	box.ResetCounts()
	got, err := gw.WiFiBlockedMACs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{stranger, "02:aa:bb:00:09:01"} {
		if !slices.ContainsFunc(got, mustMACv(m).Equal) {
			t.Errorf("%s missing after the write: %v", m, got)
		}
	}
	if _, err := gw.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := gw.WiFiSSIDs(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{wlanRuleTag, macFilterPage, clientsPage, ssidTag} {
		if n := box.PageReads(tag); n != 1 {
			t.Errorf("after the write %s read %d times, want 1", tag, n)
		}
	}
}

func TestPageCache_EveryWriteDropsThePages(t *testing.T) {
	ctx := context.Background()
	name := "Salon"
	writes := map[string]func(gw *Gateway) error{
		"block":      func(gw *Gateway) error { return gw.Block(ctx, mustMACv(stranger)) },
		"unblock":    func(gw *Gateway) error { return gw.Unblock(ctx, mustMACv("AC:BB:CC:00:00:11")) },
		"wifi-block": func(gw *Gateway) error { return gw.WiFiBlock(ctx, mustMACv(stranger)) },
		"wifi-unbl":  func(gw *Gateway) error { return gw.WiFiUnblock(ctx, mustMACv(denied1)) },
		"filter":     func(gw *Gateway) error { return gw.SetMACFilterEnabled(ctx, false) },
		"ssid":       func(gw *Gateway) error { return gw.SetWiFiSSID(ctx, ap1, domain.WiFiSSIDChange{Name: &name}) },
		"wifi-mode":  func(gw *Gateway) error { return gw.SetWiFiMode(ctx, []string{ap5}, domain.WiFiModeDisabled) },
		"forget":     func(gw *Gateway) error { gw.ForgetPages(); return nil },
		"login again": func(gw *Gateway) error {
			return gw.Login(ctx, domain.Credentials{Username: "admin", Password: "admin"})
		},
	}
	for what, write := range writes {
		t.Run(what, func(t *testing.T) {
			box, clk := banBox(), newClock()
			gw := cachedGateway(t, box, clk)
			if _, err := gw.AccessRules(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.WiFiBlockedMACs(ctx); err != nil {
				t.Fatal(err)
			}
			if err := write(gw); err != nil {
				t.Fatal(err)
			}
			box.ResetCounts()
			if _, err := gw.AccessRules(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := gw.WiFiBlockedMACs(ctx); err != nil {
				t.Fatal(err)
			}
			if box.PageReads(macFilterPage) != 1 || box.PageReads(wlanRuleTag) != 1 {
				t.Fatalf("after %s: pages served from before it: %v", what, box.PagesRead())
			}
		})
	}
}

func TestPageCache_OffReadsTheBoxEveryTime(t *testing.T) {
	box := banBox()
	srv := httptest.NewServer(box.Handler())
	t.Cleanup(srv.Close)
	gw := gatewayAt(t, srv.URL, port.RouterOptions{})
	ctx := context.Background()
	for range 2 {
		if _, err := gw.Devices(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := gw.WiFiLockBox(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, tag := range []string{clientsPage, wlanRuleTag, wlanStatusTag} {
		if n := box.PageReads(tag); n != 2 {
			t.Errorf("%s read %d times without a cache, want 2", tag, n)
		}
	}
}

// A data page whose view was the last one loaded, a moment ago, is read
// without loading that view again; any other view in between, and it is.
func TestPageCache_AViewJustLoadedIsNotLoadedAgain(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	ctx := context.Background()

	// The Wi-Fi status leaves the access-control view loaded only when a
	// write follows: the lock's own read of the table loads it once.
	if _, err := gw.WiFiLockBox(ctx); err != nil {
		t.Fatal(err)
	}
	// localNetStatus view, status page, wlanAdvanced view, policy, rules.
	if n := box.Requests(); n != 5 {
		t.Fatalf("WiFiLockBox cost %d requests, want 5", n)
	}
	// The firewall page then the Wi-Fi clients: two views, each loaded.
	box.ResetCounts()
	if _, err := gw.Devices(ctx); err != nil {
		t.Fatal(err)
	}
	if n := box.Requests(); n != 4 {
		t.Fatalf("Devices cost %d requests, want 4", n)
	}
}

func hasRule(rules []domain.AccessRule, mac string) bool {
	return slices.ContainsFunc(rules, func(r domain.AccessRule) bool { return r.MAC.Equal(mustMACv(mac)) })
}

// Within one pass (GET /api/home) a page is read once however long the box
// takes; outside it, its time runs as usual; a write still drops it.
func TestPageCache_OnePassReadsEachPageOnce(t *testing.T) {
	box, clk := banBox(), newClock()
	gw := cachedGateway(t, box, clk)
	pass := port.OnePass(context.Background())

	if _, err := gw.WiFiBlockedMACs(pass); err != nil {
		t.Fatal(err)
	}
	clk.add(10 * time.Second) // a slow box
	if _, err := gw.WiFiLockBox(pass); err != nil {
		t.Fatal(err)
	}
	if n := box.PageReads(wlanRuleTag); n != 1 {
		t.Fatalf("rule table read %d times in one pass, want 1", n)
	}
	if _, err := gw.WiFiBlockedMACs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := box.PageReads(wlanRuleTag); n != 2 {
		t.Fatalf("rule table read %d times outside the pass, want 2", n)
	}
	other := port.OnePass(context.Background())
	if _, err := gw.WiFiBlockedMACs(other); err != nil {
		t.Fatal(err)
	}
	clk.add(10 * time.Second)
	if err := gw.WiFiBlock(other, mustMACv(stranger)); err != nil {
		t.Fatal(err)
	}
	got, err := gw.WiFiBlockedMACs(other)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got, mustMACv(stranger).Equal) {
		t.Fatalf("a page from before the write in the same pass: %v", got)
	}
}
