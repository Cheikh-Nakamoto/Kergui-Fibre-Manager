package mobilecore

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// GET /api/home and the core's page cache (#154), on the demo F6600P and a
// fake clock: one call for a screen's reads, at most one read of each page
// of the box, and nothing read before a write shown after it, whoever wrote
// (the app, its watch service, the phone relay: one core).

// cachedDemo is the demo, logged in, with the page cache on (pagecache_off_test.go
// turns it off for the other tests) on clk.
func cachedDemo(t *testing.T, ttl time.Duration) (*Core, *mockrouter.F6600P, *fakeClock) {
	t.Helper()
	c := newCore(t, nil)
	clk := &fakeClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	c.pageCache, c.pageNow = ttl, clk.now
	if err := c.StartDemo(); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, c, "POST", "/api/login", `{"username":"`+DemoUsername+`","password":"`+DemoPassword+`"}`); status != http.StatusOK {
		t.Fatalf("login = %d %s", status, body)
	}
	c.mu.RLock()
	box := c.demoBox
	c.mu.RUnlock()
	return c, box, clk
}

type homePart struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

func home(t *testing.T, c *Core) map[string]homePart {
	t.Helper()
	status, body := call(t, c, "GET", "/api/home", "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/home = %d %s", status, body)
	}
	var out struct {
		Parts map[string]homePart `json:"parts"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode /api/home: %v\n%s", err, body)
	}
	return out.Parts
}

// sameJSON compares two JSON documents, whatever their layout.
func sameJSON(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		t.Fatalf("decode %s: %v", a, err)
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		t.Fatalf("decode %s: %v", b, err)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

func TestHome_AScreensReadsInOneCall(t *testing.T) {
	c, _, _ := cachedDemo(t, 4*time.Second)
	parts := home(t, c)
	if len(parts) != len(homeParts) {
		t.Fatalf("parts = %v, want %v", parts, homeParts)
	}
	for _, p := range homeParts {
		part, ok := parts[p]
		if !ok || part.Status != http.StatusOK {
			t.Fatalf("%s = %+v", p, part)
		}
		// The same answer as the route on its own. The lists of devices
		// say when each was seen, which a second read moves: their MACs
		// and marks are compared.
		status, body := call(t, c, "GET", p, "")
		if status != http.StatusOK {
			t.Fatalf("%s alone = %d %s", p, status, body)
		}
		if p == "/api/devices" || p == "/api/blocked" {
			if a, b := macsOf(t, string(part.Body)), macsOf(t, body); !slices.Equal(a, b) || len(a) == 0 {
				t.Errorf("%s: %v in /api/home, %v alone", p, a, b)
			}
			continue
		}
		if !sameJSON(t, string(part.Body), body) {
			t.Errorf("%s alone = %s\nin /api/home: %s", p, body, part.Body)
		}
	}
	// The core's marks, as /api/devices has them.
	for _, mark := range []string{`"Mark":"Self"`, `"Mark":"Owner"`} {
		if !strings.Contains(compact(t, parts["/api/devices"].Body), mark) {
			t.Errorf("%s missing from the devices part: %s", mark, parts["/api/devices"].Body)
		}
	}
}

// macsOf lists the "MAC"/"mac" fields of a list of devices, or of
// {"devices": [...]}, with the mark of each.
func macsOf(t *testing.T, body string) []string {
	t.Helper()
	var list []map[string]any
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		var wrapped struct {
			Devices []map[string]any `json:"devices"`
		}
		if err := json.Unmarshal([]byte(body), &wrapped); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		list = wrapped.Devices
	}
	var out []string
	for _, d := range list {
		mac, _ := d["MAC"].(string)
		if mac == "" {
			mac, _ = d["mac"].(string)
		}
		mark, _ := d["Mark"].(string)
		out = append(out, mac+"/"+mark)
	}
	slices.Sort(out)
	return out
}

func compact(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// What a refresh costs the box, before and after (#154): the five reads one
// after the other without the cache, as the app made them, then /api/home.
func TestHome_OnePassPerPageOfTheBox(t *testing.T) {
	before, oldBox, _ := cachedDemo(t, 0)
	// The first listing of the day also purges and checks the filter: a
	// refresh after it is what the app does all day long.
	if status, _ := call(t, before, "GET", "/api/devices", ""); status != http.StatusOK {
		t.Fatal("devices")
	}
	oldBox.ResetCounts()
	for _, p := range homeParts {
		if status, body := call(t, before, "GET", p, ""); status != http.StatusOK {
			t.Fatalf("%s = %d %s", p, status, body)
		}
	}
	separate := oldBox.Requests()

	c, box, clk := cachedDemo(t, 4*time.Second)
	box.ResetCounts()
	home(t, c)
	first := box.Requests()
	for tag, n := range box.PagesRead() {
		if n > 1 {
			t.Errorf("first /api/home: page %s read %d times, want at most 1", tag, n)
		}
	}
	clk.set(clk.now().Add(time.Minute))
	box.ResetCounts()
	home(t, c)
	again := box.Requests()
	for tag, n := range box.PagesRead() {
		if n > 1 {
			t.Errorf("/api/home: page %s read %d times, want at most 1", tag, n)
		}
	}
	t.Logf("box requests for one refresh: %d as five calls without the cache, %d for /api/home (%d the first of the day)", separate, again, first)
	if again*2 > separate {
		t.Errorf("/api/home cost %d box requests, five calls %d: want at most half", again, separate)
	}
}

func TestHome_TheWatchAndTheAppShareThePages(t *testing.T) {
	c, box, clk := cachedDemo(t, 4*time.Second)
	call(t, c, "GET", "/api/devices", "") // the first listing of the day purges
	clk.set(clk.now().Add(time.Minute))
	box.ResetCounts()
	devices(t, c) // the app
	clk.set(clk.now().Add(2 * time.Second))
	devices(t, c) // the watch service, two seconds later
	if n := box.PageReads(clientsTag); n != 1 {
		t.Fatalf("Wi-Fi clients read %d times in 2 s, want 1", n)
	}
	clk.set(clk.now().Add(4 * time.Second))
	devices(t, c)
	if n := box.PageReads(clientsTag); n != 2 {
		t.Fatalf("Wi-Fi clients read %d times once the page is old, want 2", n)
	}
}

// No page read before a write is shown after it, whoever wrote: the app, or
// the phone relay running on the same core.
func TestHome_NothingStaleAfterAWrite(t *testing.T) {
	c, _, _ := cachedDemo(t, 4*time.Second)
	const mac = "ac:bb:cc:00:00:22" // Laptop-Bureau, not blocked
	home(t, c)

	if status, body := call(t, c, "POST", "/api/devices/"+mac+"/block", ""); status != http.StatusOK {
		t.Fatalf("block = %d %s", status, body)
	}
	if !devices(t, c)[mac].Blocked {
		t.Fatal("not blocked right after the block")
	}
	if _, body := call(t, c, "GET", "/api/blocked", ""); !strings.Contains(body, mac) {
		t.Fatalf("not in /api/blocked right after the block: %s", body)
	}

	// The relay (or any client of this core) gives it back.
	c.mu.RLock()
	relay := c.relayHandler(c.routerCfg)
	c.mu.RUnlock()
	rec := httptest.NewRecorder()
	relay.ServeHTTP(rec, httptest.NewRequest("POST", "/api/devices/"+mac+"/unblock", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("unblock through the relay = %d %s", rec.Code, rec.Body)
	}
	parts := home(t, c)
	var list []device
	if err := json.Unmarshal(parts["/api/devices"].Body, &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if strings.EqualFold(d.MAC, mac) && d.Blocked {
			t.Fatal("still blocked in /api/home after the relay's unblock")
		}
	}

	// The Wi-Fi refusal and a network renamed.
	if status, body := call(t, c, "POST", "/api/devices/"+mac+"/wifi-block", ""); status != http.StatusOK {
		t.Fatalf("wifi-block = %d %s", status, body)
	}
	if _, body := call(t, c, "GET", "/api/wifi/blocked", ""); !strings.Contains(body, mac) {
		t.Fatalf("not refused right after the Wi-Fi block: %s", body)
	}
	if status, body := call(t, c, "PATCH", "/api/wifi/ssids/DEV.WIFI.AP1", `{"name":"Maison-154"}`); status != http.StatusOK {
		t.Fatalf("rename network = %d %s", status, body)
	}
	if !strings.Contains(string(home(t, c)["/api/wifi/ssids"].Body), "Maison-154") {
		t.Fatal("old network name in /api/home after the rename")
	}
}

// The demo's box is changed by the core itself, behind the gateway: a
// visitor joins, the next list shows them.
func TestHome_TheDemoVisitorIsSeenAtOnce(t *testing.T) {
	c, _, _ := cachedDemo(t, 4*time.Second)
	if _, ok := devices(t, c)[DemoVisitorMAC]; ok {
		t.Fatal("visitor there before joining")
	}
	if status, body := call(t, c, "POST", "/api/demo/visitor", `{"present":true}`); status != http.StatusOK {
		t.Fatalf("visitor = %d %s", status, body)
	}
	if _, ok := devices(t, c)[DemoVisitorMAC]; !ok {
		t.Fatal("the visitor who joined is not listed: a page from before")
	}
}

// The journal says what each call cost the box, and /api/home what the
// whole refresh did.
func TestHome_TheJournalCountsTheBoxRequests(t *testing.T) {
	c, _, _ := cachedDemo(t, 4*time.Second)
	home(t, c)
	var homeLine, devicesLine bool
	for _, e := range decodeJournal(t, c, 0, 0) {
		if strings.Contains(e.Msg, "HTTP GET /api/home -> 200") && strings.Contains(e.Msg, "box request") {
			homeLine = true
		}
		if strings.Contains(e.Msg, "HTTP GET /api/devices -> 200") && strings.Contains(e.Msg, "box request") {
			devicesLine = true
		}
	}
	if !homeLine || !devicesLine {
		t.Fatalf("journal lines with the box requests: /api/home %v, /api/devices %v", homeLine, devicesLine)
	}
}

// A box gone answers every part at once, not each after its own wait.
func TestHome_BoxGoneAnswersEveryPartAtOnce(t *testing.T) {
	box := mockrouter.NewF6600P("admin", "s3cret")
	srv := httptest.NewServer(box.Handler())
	c := newCore(t, nil)
	c.pageCache = 4 * time.Second
	if err := c.Configure(srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, c, "POST", "/api/login", `{"username":"admin","password":"s3cret"}`); status != http.StatusOK {
		t.Fatalf("login = %d %s", status, body)
	}
	srv.Close()
	parts := home(t, c)
	var gone []string
	for _, p := range homeParts {
		if parts[p].Status != http.StatusBadGateway {
			t.Errorf("%s = %+v, want 502", p, parts[p])
		}
		if strings.Contains(string(parts[p].Body), "did not answer the call before this one") {
			gone = append(gone, p)
		}
	}
	if !slices.Equal(gone, homeParts[1:]) {
		t.Fatalf("answered at once: %v, want every part after the first", gone)
	}
}

// clientsTag is the box's Wi-Fi client page, which the device list reads.
const clientsTag = "wlan_client_stat_lua.lua"

// On the real box a read takes seconds: a page read for one part still
// serves the others, though the pass lasts longer than a page is kept.
func TestHome_OnePassEvenWhenTheBoxIsSlow(t *testing.T) {
	box := mockrouter.NewF6600P("admin", "s3cret")
	clk := &fakeClock{t: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clk.set(clk.now().Add(2 * time.Second)) // each request to the box, 2 s
		box.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c := newCore(t, nil)
	c.pageCache, c.pageNow = 4*time.Second, clk.now
	if err := c.Configure(srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, c, "POST", "/api/login", `{"username":"admin","password":"s3cret"}`); status != http.StatusOK {
		t.Fatalf("login = %d %s", status, body)
	}
	call(t, c, "GET", "/api/devices", "") // the first listing of the day purges
	box.ResetCounts()
	start := clk.now()
	for p, part := range home(t, c) {
		if part.Status != http.StatusOK {
			t.Fatalf("%s = %+v", p, part)
		}
	}
	for tag, n := range box.PagesRead() {
		if n > 1 {
			t.Errorf("page %s read %d times in one /api/home, want at most 1", tag, n)
		}
	}
	t.Logf("/api/home: %d box requests, %s of box time", box.Requests(), clk.now().Sub(start))
}
