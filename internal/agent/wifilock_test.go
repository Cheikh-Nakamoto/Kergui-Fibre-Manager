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
	case k == "GET /api/wifi/lock":
		_ = json.NewEncoder(w).Encode(map[string]any{"state": b.state, "window": map[string]any{"until": ""}})
	case r.Method == http.MethodGet:
		_, _ = w.Write([]byte(`{}`))
	default:
		b.calls = append(b.calls, k+" "+strings.TrimSpace(string(body)))
		if k == "POST /api/wifi/lock/reclose" {
			b.state = "closed"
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
	for _, p := range []string{"/api/wifi/lock/reclose", "/api/wifi/lock/admit", "/api/wifi/lock/withdraw"} {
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
