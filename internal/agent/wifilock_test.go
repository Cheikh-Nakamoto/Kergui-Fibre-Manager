package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// The reserved Wi-Fi through the relay (RFC-007 D9, #109): the routes, the
// writes refused while the box model's writes are unverified (#96), « OK »
// on WhatsApp accepted only for a device the relay saw arrive during an add
// window the owner signed, the re-close at the deadline, and the state in
// the heartbeat.

const (
	lockPin   = "ab12cd34ef"
	lockGuest = "ac:bb:cc:00:00:44" // the visitor's phone that joins during the window
	lockOld   = "ac:bb:cc:00:00:55" // a device there before the window
)

// lockBox is the relay's in-memory API as far as the reserved Wi-Fi goes.
type lockBox struct {
	mu      sync.Mutex
	present []string // MACs the box lists, besides the relay itself
	state   string   // what GET /api/wifi/lock says: open, closed, window
	calls   []string // the writes, with their body
	// foundOpen is when the core found the reserved Wi-Fi opened outside
	// Kergui (#132), "" when not.
	foundOpen string
	// noLock: the core has no reserved Wi-Fi (`kergui serve` before #142).
	noLock bool
}

func (b *lockBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	switch k := r.Method + " " + r.URL.Path; {
	case k == "GET /api/devices":
		out := []map[string]string{{"MAC": arOwnMAC, "IP": arLANIP}}
		for _, m := range b.present {
			out = append(out, map[string]string{"MAC": m, "IP": "192.168.1.9"})
		}
		_ = json.NewEncoder(w).Encode(out)
	case k == "GET /api/observations":
		w.WriteHeader(http.StatusNotImplemented)
	case k == "GET /api/wifi/ssids":
		_, _ = w.Write([]byte(`[]`))
	case b.noLock && strings.HasPrefix(r.URL.Path, "/api/wifi/lock"):
		w.WriteHeader(http.StatusNotImplemented)
	case k == "GET /api/wifi/lock":
		_ = json.NewEncoder(w).Encode(map[string]any{"state": b.state, "window": map[string]any{"until": ""},
			"found_open": b.foundOpen != "", "found_open_since": b.foundOpen})
	case strings.HasPrefix(r.URL.Path, "/api/usage"):
		// No counters: the consumption snapshot's sample is not a write (#151).
		w.WriteHeader(http.StatusNotImplemented)
	case r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{}`))
	default:
		b.calls = append(b.calls, k+" "+strings.TrimSpace(string(body)))
		if k == "POST /api/wifi/lock/reclose" {
			b.state = "closed"
		}
		if k == "POST /api/wifi/lock/reserve-again" {
			if b.foundOpen == "" {
				_, _ = w.Write([]byte(`{"reserved":false}`))
				return
			}
			b.state, b.foundOpen = "closed", ""
			_, _ = w.Write([]byte(`{"reserved":true}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}

func (b *lockBox) set(state string, present ...string) {
	b.mu.Lock()
	b.state, b.present = state, present
	b.mu.Unlock()
}

func (b *lockBox) writes() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.calls...)
}

type lockWorld struct {
	t       *testing.T
	owner   *trust.Identity
	hubKey  *trust.Identity
	member  *trust.Identity
	box     *lockBox
	hub     *fakeHub
	agent   *Agent
	clock   *arClock
	version uint64
}

// newLockWorld is a relay in front of a box whose reserved-Wi-Fi writes are
// verified (or not), with the hub's narrow key delegated.
func newLockWorld(t *testing.T, verified bool) *lockWorld {
	t.Helper()
	gen := func() *trust.Identity {
		id, err := trust.Generate(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	w := &lockWorld{t: t, owner: gen(), hubKey: gen(), member: gen(), box: &lockBox{state: "closed", present: []string{lockOld}},
		hub: &fakeHub{}, clock: &arClock{t: arT0}}
	relay := gen()
	b := trust.Bundle{
		TenantID: arTenant, Version: 1, IssuedAt: arT0, Owner: w.owner.Public(),
		Network: trust.Network{RouterPin: lockPin},
		Relays:  []trust.Relay{{AgentID: arAgent, Kind: "phone", Keys: relay.Public()}},
	}
	if err := b.Delegate(w.member.Public(), trust.ScopeControl, "Awa", arT0); err != nil {
		t.Fatal(err)
	}
	b.Delegations = append(b.Delegations, trust.Delegation{Keys: w.hubKey.Public(), Scope: trust.ScopeHubBlock, Label: "WhatsApp"})
	s, err := trust.Sign(w.owner, trust.DomainBundle, b)
	if err != nil {
		t.Fatal(err)
	}
	w.hub.bundle = s
	srv := httptest.NewServer(w.hub)
	t.Cleanup(srv.Close)
	ag, err := New(Config{
		HubURL: srv.URL, Handler: w.box,
		State: &MemoryState{Data: StateData{
			HubURL: srv.URL, AgentID: arAgent, TenantID: arTenant, Token: "kga_test",
			Identity: relay.Marshal(), OwnerKey: w.owner.Public().SigningKey(),
		}},
		Router: func(context.Context) (string, error) { return lockPin, nil },
		LANIP:  arLANIP,
		Clock:  w.clock.now,
		Endpoints: func(context.Context) ([]domain.EndpointDoc, error) {
			return []domain.EndpointDoc{
				{Operation: "wifi_lock", Verified: verified},
				{Operation: "wifi_lock_write", Verified: verified},
				{Operation: "block", Verified: true},
			}, nil
		},
		Timings: Timings{Heartbeat: time.Second, LongPoll: time.Millisecond, SnapshotEvery: time.Minute, HubTimeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	w.agent = ag
	w.agent.tick(context.Background()) // the lease, the bundle, the first look at the devices
	return w
}

// window is the owner's phone signing an add window (and the relay
// picking it up on its next heartbeat). A zero until withdraws it.
func (w *lockWorld) window(start, until time.Time) {
	w.t.Helper()
	w.version++
	p := trust.Policy{TenantID: arTenant, Version: w.version, IssuedAt: w.clock.now()}
	if !until.IsZero() {
		p.WiFiWindow = &trust.WiFiWindow{Box: lockPin, APs: []string{"DEV.WIFI.AP1", "DEV.WIFI.AP5"}, Start: start, Until: until}
	}
	s, err := trust.Sign(w.owner, trust.DomainPolicy, p)
	if err != nil {
		w.t.Fatal(err)
	}
	w.hub.mu.Lock()
	w.hub.policy, w.hub.policyVer = s, w.version
	w.hub.mu.Unlock()
}

// at moves the clock and runs one round of the relay.
func (w *lockWorld) at(t time.Time) {
	w.clock.set(t)
	w.agent.tick(context.Background())
}

func (w *lockWorld) send(id *trust.Identity, method, path, body string) (int, string) {
	w.t.Helper()
	var b []byte
	if body != "" {
		b = []byte(body)
	}
	sc, err := trust.NewCommand(id, arTenant, method, path, b, w.clock.now(), 30*time.Second)
	if err != nil {
		w.t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	status, raw := w.agent.run(context.Background(), &queuedCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc, Body: b})
	return status, string(raw)
}

func TestLock_RoutesThroughTheRelay(t *testing.T) {
	for _, c := range []struct {
		method, path, target string
	}{
		{http.MethodGet, "/api/wifi/lock", ""},
		{http.MethodPost, "/api/wifi/lock/close", ""},
		{http.MethodPost, "/api/wifi/lock/open", ""},
		{http.MethodPost, "/api/wifi/lock/window", ""},
		{http.MethodPut, "/api/approvals/ac:bb:cc:00:00:44", ""},
		{http.MethodDelete, "/api/approvals/ac:bb:cc:00:00:44", ""},
	} {
		if _, err := checkAllowed(c.method, c.path); err != nil {
			t.Errorf("%s %s refused: %v", c.method, c.path, err)
		}
	}
	// The relay's own routes are not the hub's to ask for.
	for _, p := range []string{"/api/wifi/lock/reclose", "/api/wifi/lock/admit", "/api/wifi/lock/withdraw",
		"/api/wifi/lock/adopt", "/api/wifi/lock/reserve-again"} {
		if _, err := checkAllowed(http.MethodPost, p); err == nil {
			t.Errorf("POST %s is reachable from the hub", p)
		}
	}
	if _, err := checkAllowed(http.MethodPut, "/api/approvals"); err == nil {
		t.Error("PUT /api/approvals (the whole list) is reachable from the hub")
	}
}

// TestLock_WritesAreRefusedUntilVerified (#96): the box model's reserved
// Wi-Fi writes have not run on a live box yet, so through the relay each
// write is refused as unverified; the read and the close's preview run.
func TestLock_WritesAreRefusedUntilVerified(t *testing.T) {
	w := newLockWorld(t, false)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/wifi/lock/close", ""},
		{http.MethodPost, "/api/wifi/lock/open", ""},
		{http.MethodPost, "/api/wifi/lock/window", `{"action":"open"}`},
		{http.MethodPost, "/api/wifi/lock/window", `{"action":"extend"}`},
		{http.MethodPut, "/api/approvals/" + lockGuest, ""},
		{http.MethodDelete, "/api/approvals/" + lockGuest, ""},
	} {
		status, body := w.send(w.owner, c.method, c.path, c.body)
		if status != http.StatusNotImplemented || !strings.Contains(body, `"unverified"`) {
			t.Errorf("%s %s %s = %d %s, want 501 unverified", c.method, c.path, c.body, status, body)
		}
	}
	if got := w.box.writes(); len(got) != 0 {
		t.Fatalf("the box was written: %v", got)
	}
	if status, body := w.send(w.owner, http.MethodGet, "/api/wifi/lock", ""); status != http.StatusOK {
		t.Errorf("the read = %d %s", status, body)
	}
	if status, body := w.send(w.owner, http.MethodPost, "/api/wifi/lock/close", `{"preview":true}`); status != http.StatusOK {
		t.Errorf("the close's preview = %d %s", status, body)
	}
}

// TestLock_CloseFromAwayNeedsTheRelayAuthorised: « Fermer » through the
// relay is allowed when the relay is in the allow list it builds, which it
// is when it knows its own address; otherwise it is refused before the box.
func TestLock_CloseFromAwayNeedsTheRelayAuthorised(t *testing.T) {
	w := newLockWorld(t, true)
	if status, body := w.send(w.owner, http.MethodPost, "/api/wifi/lock/close", `{}`); status != http.StatusOK {
		t.Fatalf("close = %d %s", status, body)
	}
	lost := newLockWorld(t, true)
	lost.agent.cfg.LANIP, lost.agent.ownMAC = "", ""
	status, body := lost.send(lost.owner, http.MethodPost, "/api/wifi/lock/close", `{}`)
	if status != http.StatusConflict || !strings.Contains(body, `"relay_unknown"`) {
		t.Fatalf("a relay that does not know its address closes: %d %s", status, body)
	}
	if got := lost.box.writes(); len(got) != 0 {
		t.Fatalf("the box was written: %v", got)
	}
}

// TestLock_HubOKDuringASignedWindow is the security of WhatsApp « OK »
// while the Wi-Fi is reserved to the house: the hub's narrow key gets an
// authorisation through only for an address the relay saw arrive itself
// during a window the owner's phone signed and that still runs.
func TestLock_HubOKDuringASignedWindow(t *testing.T) {
	start := arT0.Add(time.Minute)
	until := start.Add(5 * time.Minute)
	refused := func(t *testing.T, w *lockWorld, mac, code string) {
		t.Helper()
		status, body := w.send(w.hubKey, http.MethodPut, "/api/approvals/"+mac, "")
		if status != http.StatusForbidden || !strings.Contains(body, `"`+code+`"`) {
			t.Fatalf("OK for %s = %d %s, want 403 %s", mac, status, body, code)
		}
		if got := w.box.writes(); len(got) != 0 {
			t.Fatalf("the box was written: %v", got)
		}
	}

	t.Run("no window signed", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(time.Minute))
		refused(t, w, lockGuest, "no_window")
	})
	t.Run("a window over", func(t *testing.T) {
		w := newLockWorld(t, true)
		short := start.Add(2 * time.Minute)
		w.window(start, short)
		w.at(start)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(90 * time.Second))
		w.clock.set(short.Add(time.Second)) // within the lease: no round in between
		refused(t, w, lockGuest, "window_over")
	})
	t.Run("a window signed by someone else than the owner", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.version++
		s, err := trust.Sign(w.hubKey, trust.DomainPolicy, trust.Policy{TenantID: arTenant, Version: w.version,
			WiFiWindow: &trust.WiFiWindow{Box: lockPin, Start: start, Until: until}})
		if err != nil {
			t.Fatal(err)
		}
		w.hub.mu.Lock()
		w.hub.policy, w.hub.policyVer = s, w.version
		w.hub.mu.Unlock()
		w.at(start)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(time.Minute))
		refused(t, w, lockGuest, "no_window")
	})
	t.Run("a device there before the window", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.window(start, until)
		w.at(start)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(time.Minute))
		refused(t, w, lockOld, "not_arrived")
	})
	t.Run("a device that arrived before the window", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.box.set("closed", lockOld, lockGuest) // on the cable, say, before the window
		w.at(arT0.Add(time.Minute))
		later := arT0.Add(3 * time.Minute)
		w.window(later, later.Add(5*time.Minute))
		w.at(later.Add(time.Minute))
		refused(t, w, lockGuest, "not_arrived")
	})
	t.Run("a device the relay never saw", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.window(start, until)
		w.at(start.Add(time.Minute))
		refused(t, w, "ac:bb:cc:00:00:66", "not_arrived")
	})
	t.Run("a device that arrived during the window", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.window(start, until)
		w.at(start)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(time.Minute))
		status, body := w.send(w.hubKey, http.MethodPut, "/api/approvals/"+lockGuest, "")
		if status != http.StatusOK {
			t.Fatalf("OK = %d %s", status, body)
		}
		got := w.box.writes()
		if len(got) != 1 || !strings.HasPrefix(got[0], "POST /api/wifi/lock/admit ") ||
			!strings.Contains(got[0], lockGuest) || !strings.Contains(got[0], "DEV.WIFI.AP5") {
			t.Fatalf("the box got %v, want one admit of the guest on the window's networks", got)
		}
	})
	t.Run("still refused while the writes are unverified", func(t *testing.T) {
		w := newLockWorld(t, false)
		w.window(start, until)
		w.at(start)
		w.box.set("window", lockOld, lockGuest)
		w.at(start.Add(time.Minute))
		status, body := w.send(w.hubKey, http.MethodPut, "/api/approvals/"+lockGuest, "")
		if status != http.StatusNotImplemented || !strings.Contains(body, `"unverified"`) {
			t.Fatalf("OK = %d %s, want 501 unverified", status, body)
		}
	})
	t.Run("the window re-signed for « Encore 5 min »", func(t *testing.T) {
		w := newLockWorld(t, true)
		w.window(start, until)
		w.at(start)
		w.box.set("window", lockOld)
		w.at(until.Add(-time.Minute))
		w.window(start, until.Add(5*time.Minute)) // « Encore 5 min »
		w.box.set("window", lockOld, lockGuest)
		w.at(until.Add(time.Minute))
		if status, body := w.send(w.hubKey, http.MethodPut, "/api/approvals/"+lockGuest, ""); status != http.StatusOK {
			t.Fatalf("OK in the extension = %d %s", status, body)
		}
	})
}

// TestLock_OwnerApprovalNeedsNoWindow: a co-owner away from home authorises
// a new phone (D10): their signed command is not the hub's, no window needed.
func TestLock_OwnerApprovalNeedsNoWindow(t *testing.T) {
	w := newLockWorld(t, true)
	status, body := w.send(w.member, http.MethodPut, "/api/approvals/"+lockGuest, "")
	if status != http.StatusOK {
		t.Fatalf("a co-owner's authorisation = %d %s", status, body)
	}
	if got := w.box.writes(); len(got) != 1 || !strings.HasPrefix(got[0], "POST /api/wifi/lock/admit ") {
		t.Fatalf("the box got %v", got)
	}
	// Withdrawing the relay itself would shut the household's remote access.
	status, body = w.send(w.owner, http.MethodDelete, "/api/approvals/"+arOwnMAC, "")
	if status != http.StatusForbidden {
		t.Fatalf("withdrawing the relay = %d %s", status, body)
	}
}

// TestLock_RelayClosesAgainAtTheDeadline: the relay closes the networks of
// the signed window again at its deadline, once, and says so in its
// heartbeat: window while it runs, closed after.
func TestLock_RelayClosesAgainAtTheDeadline(t *testing.T) {
	w := newLockWorld(t, true)
	start := arT0.Add(time.Minute)
	until := start.Add(5 * time.Minute)
	w.window(start, until)
	w.box.set("open", lockOld)
	w.at(start)
	w.at(start.Add(2 * time.Minute))
	if got := w.box.writes(); len(got) != 0 {
		t.Fatalf("closed before the deadline: %v", got)
	}
	if st, u := w.hub.lastLock(); st != "window" || u != until.UTC().Format(time.RFC3339) {
		t.Fatalf("heartbeat = %q %q, want window until %s", st, u, until)
	}
	w.at(until)
	w.at(until.Add(time.Minute))
	got := w.box.writes()
	if len(got) != 1 || !strings.HasPrefix(got[0], "POST /api/wifi/lock/reclose ") || !strings.Contains(got[0], "DEV.WIFI.AP1") {
		t.Fatalf("the box got %v, want one re-close of the window's networks", got)
	}
	w.at(until.Add(2 * time.Minute))
	if st, _ := w.hub.lastLock(); st != "closed" {
		t.Fatalf("heartbeat after the re-close = %q, want closed", st)
	}
}

// TestLock_NoRecloseWhileUnverified: an unverified box model is not written,
// so the heartbeat keeps saying window past the deadline, which is how the
// hub knows to tell the household (« resté ouvert »).
func TestLock_NoRecloseWhileUnverified(t *testing.T) {
	w := newLockWorld(t, false)
	start := arT0.Add(time.Minute)
	until := start.Add(5 * time.Minute)
	w.window(start, until)
	w.box.set("open", lockOld)
	w.at(start)
	w.at(until.Add(time.Minute))
	w.at(until.Add(2 * time.Minute))
	if got := w.box.writes(); len(got) != 0 {
		t.Fatalf("the box was written: %v", got)
	}
	if st, u := w.hub.lastLock(); st != "window" || u != until.UTC().Format(time.RFC3339) {
		t.Fatalf("heartbeat = %q %q, want window until %s", st, u, until)
	}
}

// TestLock_HeartbeatSaysTheState: closed, open, or nothing on a box without
// the reserved Wi-Fi.
func TestLock_HeartbeatSaysTheState(t *testing.T) {
	w := newLockWorld(t, true)
	w.at(arT0.Add(time.Minute))
	if st, _ := w.hub.lastLock(); st != "closed" {
		t.Fatalf("heartbeat = %q, want closed", st)
	}
	w.box.set("open", lockOld)
	w.at(arT0.Add(2 * time.Minute))
	w.at(arT0.Add(3 * time.Minute))
	if st, u := w.hub.lastLock(); st != "open" || u != "" {
		t.Fatalf("heartbeat = %q %q, want open", st, u)
	}
	w.box.set("", lockOld)
	w.at(arT0.Add(4 * time.Minute))
	w.at(arT0.Add(5 * time.Minute))
	if st, _ := w.hub.lastLock(); st != "" {
		t.Fatalf("heartbeat = %q, want nothing", st)
	}
}

// TestLock_BlockTakesTheDeviceOffTheAllowList: « 1 » on WhatsApp is
// « Couper internet »; the Wi-Fi reserved, it also takes the device off the
// allow list (D5). A relay is never taken off it (#106).
func TestLock_BlockTakesTheDeviceOffTheAllowList(t *testing.T) {
	w := newLockWorld(t, true)
	w.box.set("closed", lockOld, lockGuest)
	w.at(arT0.Add(time.Minute))
	status, body := w.send(w.hubKey, http.MethodPost, "/api/devices/"+lockGuest+"/block", "")
	if status != http.StatusOK {
		t.Fatalf("block = %d %s", status, body)
	}
	got := w.box.writes()
	if len(got) != 2 || !strings.HasPrefix(got[0], "POST /api/devices/"+lockGuest+"/block") ||
		!strings.HasPrefix(got[1], "POST /api/wifi/lock/withdraw ") || !strings.Contains(got[1], lockGuest) {
		t.Fatalf("the box got %v, want the block then the withdrawal", got)
	}

	open := newLockWorld(t, true)
	open.box.set("open", lockOld, lockGuest)
	open.at(arT0.Add(time.Minute))
	if status, body := open.send(open.hubKey, http.MethodPost, "/api/devices/"+lockGuest+"/block", ""); status != http.StatusOK {
		t.Fatalf("block = %d %s", status, body)
	}
	if got := open.box.writes(); len(got) != 1 {
		t.Fatalf("the Wi-Fi open, the box got %v, want the block alone", got)
	}

	unverified := newLockWorld(t, false)
	unverified.box.set("closed", lockOld, lockGuest)
	unverified.at(arT0.Add(time.Minute))
	if status, body := unverified.send(unverified.hubKey, http.MethodPost, "/api/devices/"+lockGuest+"/block", ""); status != http.StatusOK {
		t.Fatalf("block = %d %s", status, body)
	}
	if got := unverified.box.writes(); len(got) != 1 {
		t.Fatalf("unverified, the box got %v, want the block alone", got)
	}
}

// TestLock_TheRelayMarksItselfInItsDeviceList: the owner's core learns the
// relay's address from the list the relay signs, so « Réserver à la maison »
// lets the relay in. Every other field stays as the box said it.
func TestLock_TheRelayMarksItselfInItsDeviceList(t *testing.T) {
	w := newLockWorld(t, true)
	body, err := buildDevices(w.agent, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, d := range list {
		if d["Relay"] == true {
			marked++
			if d["MAC"] != arOwnMAC || d["IP"] != arLANIP {
				t.Errorf("marked %v, want the relay", d)
			}
		}
	}
	if marked != 1 || len(list) != 2 {
		t.Fatalf("devices = %s, want the relay marked once", body)
	}
}

// --- #132: the household's wish, and « Le refermer » from WhatsApp ---------

// lastFoundOpen is what the last heartbeat said of an opening outside
// Kergui.
func (h *fakeHub) lastFoundOpen() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.foundOpen) == 0 {
		return ""
	}
	return h.foundOpen[len(h.foundOpen)-1]
}

// wish is the owner's phone signing the household's wish for the Wi-Fi.
func (w *lockWorld) wish(reserved bool, since time.Time) {
	w.t.Helper()
	w.version++
	p := trust.Policy{TenantID: arTenant, Version: w.version, IssuedAt: w.clock.now(),
		WiFiIntent: &trust.WiFiIntent{Box: lockPin, Reserved: reserved, HouseholdAPs: []string{"DEV.WIFI.AP1"},
			VisitorAPs: []string{"DEV.WIFI.AP5"}, Since: since}}
	s, err := trust.Sign(w.owner, trust.DomainPolicy, p)
	if err != nil {
		w.t.Fatal(err)
	}
	w.hub.mu.Lock()
	w.hub.policy, w.hub.policyVer = s, w.version
	w.hub.mu.Unlock()
}

func (w *lockWorld) adopted() []string {
	var out []string
	for _, c := range w.box.writes() {
		if strings.HasPrefix(c, "POST /api/wifi/lock/adopt ") {
			out = append(out, c)
		}
	}
	return out
}

// The relay hands the household's wish the owner signed to its core, once
// per wish; the core keeps the later of its own and this one (usecase).
func TestLock_TheRelayTakesTheSignedWish(t *testing.T) {
	w := newLockWorld(t, false)
	since := arT0.Add(-time.Hour)
	w.wish(true, since)
	w.at(arT0.Add(time.Second))
	got := w.adopted()
	if len(got) != 1 || !strings.Contains(got[0], `"reserved":true`) || !strings.Contains(got[0], since.Format(time.RFC3339)) ||
		!strings.Contains(got[0], `"household_aps":["DEV.WIFI.AP1"]`) || !strings.Contains(got[0], `"visitor_aps":["DEV.WIFI.AP5"]`) {
		t.Fatalf("adopt calls = %v", got)
	}
	w.at(arT0.Add(2 * time.Minute))
	if got := w.adopted(); len(got) != 1 {
		t.Fatalf("the same wish was handed again: %v", got)
	}
	w.wish(false, arT0)
	w.at(arT0.Add(4 * time.Minute))
	if got := w.adopted(); len(got) != 2 || !strings.Contains(got[1], `"reserved":false`) {
		t.Fatalf("the reopening was not handed: %v", got)
	}

	// A wish for another box is not this relay's.
	other := newLockWorld(t, false)
	other.version++
	s, _ := trust.Sign(other.owner, trust.DomainPolicy, trust.Policy{TenantID: arTenant, Version: other.version,
		WiFiIntent: &trust.WiFiIntent{Box: "ffff", Reserved: true, Since: since}})
	other.hub.mu.Lock()
	other.hub.policy, other.hub.policyVer = s, other.version
	other.hub.mu.Unlock()
	other.at(arT0.Add(time.Second))
	if got := other.adopted(); len(got) != 0 {
		t.Fatalf("another box's wish was handed: %v", got)
	}
}

// The heartbeat says when the core found the reserved Wi-Fi opened outside
// Kergui, so the hub tells the household once; nothing while it is not.
func TestLock_HeartbeatSaysFoundOpen(t *testing.T) {
	w := newLockWorld(t, false)
	w.at(arT0.Add(time.Second))
	if last := w.hub.lastFoundOpen(); last != "" {
		t.Fatalf("found open = %q on a reserved box", last)
	}
	at := arT0.Add(time.Minute).UTC().Format(time.RFC3339)
	w.box.mu.Lock()
	w.box.state, w.box.foundOpen = "open", at
	w.box.mu.Unlock()
	w.at(arT0.Add(2 * time.Minute))
	w.at(arT0.Add(2*time.Minute + time.Second))
	if last := w.hub.lastFoundOpen(); last != at {
		t.Fatalf("found open = %q, want %s", last, at)
	}
	if state, _ := w.hub.lastLock(); state != "open" {
		t.Fatalf("state = %v", state)
	}
}

// « Le refermer » on WhatsApp is the hub's narrow key asking POST
// /api/wifi/lock/close. The relay runs it only while its core finds the
// Wi-Fi the household reserved open outside Kergui, after the box model's
// writes are validated, and then reserves it again itself: never the close
// the hub's body would ask (a preview to slip past the check included).
func TestLock_HubReserveAgain(t *testing.T) {
	foundOpen := func(w *lockWorld) {
		w.box.mu.Lock()
		w.box.state, w.box.foundOpen = "open", arT0.UTC().Format(time.RFC3339)
		w.box.mu.Unlock()
	}
	t.Run("found open: reserved again", func(t *testing.T) {
		w := newLockWorld(t, true)
		foundOpen(w)
		status, body := w.send(w.hubKey, http.MethodPost, trust.PathWiFiLockClose, `{"visitors_closed":true,"visitor_aps":[]}`)
		if status != http.StatusOK || !strings.Contains(body, `"reserved":true`) {
			t.Fatalf("« Le refermer » = %d %s", status, body)
		}
		got := w.box.writes()
		if len(got) != 1 || strings.TrimSpace(got[0]) != "POST /api/wifi/lock/reserve-again" {
			t.Fatalf("writes = %v, want the reservation again alone", got)
		}
	})
	t.Run("not found open: refused, nothing written", func(t *testing.T) {
		w := newLockWorld(t, true)
		status, body := w.send(w.hubKey, http.MethodPost, trust.PathWiFiLockClose, "")
		if status != http.StatusConflict || !strings.Contains(body, `"not_found_open"`) {
			t.Fatalf("« Le refermer » on a reserved box = %d %s", status, body)
		}
		if got := w.box.writes(); len(got) != 0 {
			t.Fatalf("writes = %v", got)
		}
	})
	t.Run("unverified box model: refused, a preview body included", func(t *testing.T) {
		w := newLockWorld(t, false)
		foundOpen(w)
		for _, b := range []string{"", `{"preview":true}`} {
			status, body := w.send(w.hubKey, http.MethodPost, trust.PathWiFiLockClose, b)
			if status != http.StatusNotImplemented || !strings.Contains(body, `"unverified"`) {
				t.Fatalf("« Le refermer » %s = %d %s, want 501 unverified", b, status, body)
			}
		}
		if got := w.box.writes(); len(got) != 0 {
			t.Fatalf("writes = %v", got)
		}
	})
	t.Run("the owner's close is still the close", func(t *testing.T) {
		w := newLockWorld(t, true)
		foundOpen(w)
		if status, body := w.send(w.owner, http.MethodPost, trust.PathWiFiLockClose, `{}`); status != http.StatusOK {
			t.Fatalf("the owner's close = %d %s", status, body)
		}
		if got := w.box.writes(); len(got) != 1 || !strings.HasPrefix(got[0], "POST /api/wifi/lock/close") {
			t.Fatalf("writes = %v", got)
		}
	})
}

// TestLock_TheOwnersListsTravelInTheSignedCommand (#160): « Réserver » from
// away carries the devices the owner chose for each network in the command
// the owner signed; the relay hands that body to its core as it is, never a
// list of its own (D9).
func TestLock_TheOwnersListsTravelInTheSignedCommand(t *testing.T) {
	w := newLockWorld(t, true)
	body := `{"allow":{"DEV.WIFI.AP1":["02:aa:bb:00:00:01"],"DEV.WIFI.AP5":[]}}`
	if status, out := w.send(w.owner, http.MethodPost, "/api/wifi/lock/close", body); status != http.StatusOK {
		t.Fatalf("close = %d %s", status, out)
	}
	got := w.box.writes()
	if len(got) != 1 || got[0] != "POST /api/wifi/lock/close "+body {
		t.Fatalf("the core got %v, want the owner's body as signed", got)
	}
}
