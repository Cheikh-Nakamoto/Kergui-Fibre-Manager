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

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/snapshot"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// Issue #151: every screen the app opens through the relay opens on a
// snapshot the relay signed, not on a command (3.5 to 24 s each through the
// relay, measured 2026-11-29). Besides the device list, the relay pushes the
// reserved Wi-Fi, the Wi-Fi deny list and the month's consumption, each at
// its pace and, but for the consumption, again right after a write that
// changes it.

const kindsGuest = "ac:bb:cc:00:00:61"

// kindsBox is the relay's in-memory API for the reads the snapshots make,
// and a Wi-Fi cut that changes the deny list.
type kindsBox struct {
	mu      sync.Mutex
	denied  []string
	samples int
	reads   map[string]int
	// cannot: the box model has no reserved Wi-Fi nor Wi-Fi access control.
	cannot bool
}

func (b *kindsBox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, _ = io.Copy(io.Discard, r.Body)
	if b.reads == nil {
		b.reads = map[string]int{}
	}
	if r.Method == http.MethodGet {
		b.reads[r.URL.Path]++
	}
	switch k := r.Method + " " + r.URL.Path; {
	case k == "GET /api/devices":
		_ = json.NewEncoder(w).Encode([]map[string]string{{"MAC": arOwnMAC, "IP": arLANIP}, {"MAC": kindsGuest, "IP": "192.168.1.61"}})
	case k == "GET /api/observations", k == "GET /api/labels":
		w.WriteHeader(http.StatusNotImplemented)
	case k == "GET /api/wifi/ssids":
		_, _ = w.Write([]byte(`[{"ID":"DEV.WIFI.AP1","Name":"MonWiFi-2G","Enabled":true}]`))
	case b.cannot && (strings.HasPrefix(r.URL.Path, "/api/wifi/lock") || r.URL.Path == "/api/wifi/blocked"):
		w.WriteHeader(http.StatusNotImplemented)
	case k == "GET /api/wifi/lock":
		_, _ = w.Write([]byte(`{"state":"closed","aps":[],"window":{"until":""},"cut":[]}`))
	case k == "GET /api/wifi/blocked":
		_ = json.NewEncoder(w).Encode(append([]string{}, b.denied...))
	case k == "POST /api/usage/sample":
		b.samples++
		_, _ = w.Write([]byte(`{}`))
	case k == "GET /api/usage":
		_, _ = w.Write([]byte(`[{"mac":"` + kindsGuest + `","period":"2026-11","bytes":42,"sent":2,"received":40,` +
			`"days":[{"day":"2026-11-22","bytes":42,"sent":2,"received":40}]}]`))
	case k == "POST /api/devices/"+kindsGuest+"/wifi-block":
		b.denied = append(b.denied, kindsGuest)
		_, _ = w.Write([]byte(`{}`))
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/wifi/ssids/"):
		_, _ = w.Write([]byte(`{}`))
	default:
		http.NotFound(w, r)
	}
}

func (b *kindsBox) readsOf(path string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.reads[path]
}

// kindsHub keeps every snapshot pushed, opened with the relay's key as the
// app's core opens them, and hands the relay one command when given one.
type kindsHub struct {
	mu      sync.Mutex
	t       *testing.T
	relay   trust.PublicKeys
	bundle  trust.Signed[trust.Bundle]
	pushed  []trust.Snapshot
	pending *queuedCommand
}

func (h *kindsHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch k := r.Method + " " + r.URL.Path; {
	case k == "POST /relay/v1/heartbeat":
		_ = json.NewEncoder(w).Encode(heartbeatResponse{Lease: leaseActive, Epoch: 1, TTLSeconds: 60, BundleVersion: 1})
	case k == "GET /relay/v1/trust":
		_ = json.NewEncoder(w).Encode(h.bundle)
	case k == "GET /relay/v1/commands":
		if h.pending == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_ = json.NewEncoder(w).Encode(h.pending)
		h.pending = nil
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/relay/v1/commands/"):
		w.WriteHeader(http.StatusNoContent)
	case k == "POST /relay/v1/snapshots":
		var signed trust.SignedSnapshot
		if err := json.NewDecoder(r.Body).Decode(&signed); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		snap, err := signed.Open(trust.DomainSnapshot, h.relay.SigningKey())
		if err != nil {
			h.t.Errorf("a snapshot the relay's key does not open: %v", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.pushed = append(h.pushed, snap)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

// take returns the snapshots pushed since the last call, by kind.
func (h *kindsHub) take() map[string][]trust.Snapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := map[string][]trust.Snapshot{}
	for _, s := range h.pushed {
		out[s.Kind] = append(out[s.Kind], s)
	}
	h.pushed = nil
	return out
}

type kindsWorld struct {
	t     *testing.T
	owner *trust.Identity
	box   *kindsBox
	hub   *kindsHub
	clock *arClock
	agent *Agent
}

func newKindsWorld(t *testing.T, box *kindsBox) *kindsWorld {
	t.Helper()
	owner, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w := &kindsWorld{t: t, owner: owner, box: box, clock: &arClock{t: arT0},
		hub: &kindsHub{t: t, relay: relay.Public()}}
	w.hub.bundle, err = trust.Sign(owner, trust.DomainBundle, trust.Bundle{
		TenantID: arTenant, Version: 1, IssuedAt: arT0, Owner: owner.Public(),
		Relays: []trust.Relay{{AgentID: arAgent, Kind: "pc", Keys: relay.Public()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(w.hub)
	t.Cleanup(srv.Close)
	w.agent, err = New(Config{
		HubURL: srv.URL, Handler: box,
		State: &MemoryState{Data: StateData{
			HubURL: srv.URL, AgentID: arAgent, TenantID: arTenant, Token: "kga_test",
			Identity: relay.Marshal(), OwnerKey: owner.Public().SigningKey(),
		}},
		LANIP: arLANIP,
		Clock: w.clock.now,
		Timings: Timings{Heartbeat: time.Second, LongPoll: time.Millisecond, SnapshotEvery: time.Minute,
			ObservationsEvery: 15 * time.Second, SSIDEvery: 5 * time.Minute, UsageEvery: 2 * time.Minute,
			HubTimeout: 5 * time.Second},
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// at moves the relay's clock to arT0 + d and runs one turn of its loop.
func (w *kindsWorld) at(d time.Duration) map[string][]trust.Snapshot {
	w.clock.set(arT0.Add(d))
	w.agent.tick(context.Background())
	return w.hub.take()
}

// queue hands the relay a command the owner signed, for its next long poll.
func (w *kindsWorld) queue(method, path, body string) {
	w.t.Helper()
	sc, err := trust.NewCommand(w.owner, arTenant, method, path, []byte(body), w.clock.now(), 30*time.Second)
	if err != nil {
		w.t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	w.hub.mu.Lock()
	w.hub.pending = &queuedCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc, Body: []byte(body)}
	w.hub.mu.Unlock()
}

func TestSnapshots_TheScreensKindsAreSignedAndPushed(t *testing.T) {
	w := newKindsWorld(t, &kindsBox{denied: []string{"ac:bb:cc:00:00:62"}})
	got := w.at(0)
	for kind, want := range map[string]string{
		snapshot.KindWiFiLock:    `"state":"closed"`,
		snapshot.KindWiFiBlocked: `["ac:bb:cc:00:00:62"]`,
		snapshot.KindUsage:       `"days":[{"day":"2026-11-22"`,
	} {
		snaps := got[kind]
		if len(snaps) != 1 {
			t.Fatalf("%s: %d snapshots on the first round, want 1 (pushed: %v)", kind, len(snaps), keysOf(got))
		}
		s := snaps[0]
		if s.TenantID != arTenant || s.AgentID != arAgent || !s.AsOf.Equal(arT0) {
			t.Errorf("%s: snapshot for %s by %s as of %s", kind, s.TenantID, s.AgentID, s.AsOf)
		}
		if !strings.Contains(string(s.Body), want) {
			t.Errorf("%s: body %s, want the API's answer as it is (%s)", kind, s.Body, want)
		}
	}
	// The consumption is this month as of now: sampled first.
	if w.box.samples != 1 {
		t.Errorf("%d samples before the consumption snapshot, want 1", w.box.samples)
	}
	// The reserved Wi-Fi is read once for its snapshot and the heartbeat.
	if n := w.box.readsOf("/api/wifi/lock"); n != 1 {
		t.Errorf("the reserved Wi-Fi was read %d times in a round, want once", n)
	}
	if state, _, _ := w.agent.lockReport(); state != LockClosed {
		t.Errorf("the heartbeat says the reserved Wi-Fi is %q, want closed", state)
	}
}

func TestSnapshots_EachKindAtItsPace(t *testing.T) {
	w := newKindsWorld(t, &kindsBox{})
	w.at(0)
	if got := w.at(30 * time.Second); len(got[snapshot.KindWiFiLock])+len(got[snapshot.KindWiFiBlocked])+len(got[snapshot.KindUsage]) != 0 {
		t.Fatalf("after 30 s: %v, want only the observations", keysOf(got))
	}
	got := w.at(time.Minute)
	if len(got[snapshot.KindWiFiLock]) != 1 || len(got[snapshot.KindWiFiBlocked]) != 1 || len(got[snapshot.KindUsage]) != 0 {
		t.Fatalf("after a minute: %v, want the reserved Wi-Fi and the deny list, not the consumption", keysOf(got))
	}
	got = w.at(2 * time.Minute)
	if len(got[snapshot.KindUsage]) != 1 {
		t.Fatalf("after two minutes: %v, want the consumption", keysOf(got))
	}
}

func TestSnapshots_AWritePushesWhatItChanged(t *testing.T) {
	w := newKindsWorld(t, &kindsBox{})
	w.at(0)

	// A Wi-Fi cut: the deny list, the reserved Wi-Fi's lists and the device
	// list are read again at once; the networks and the consumption are not.
	w.queue(http.MethodPost, "/api/devices/"+kindsGuest+"/wifi-block", "")
	got := w.at(10 * time.Second)
	blocked := got[snapshot.KindWiFiBlocked]
	if len(blocked) != 1 || !strings.Contains(string(blocked[0].Body), kindsGuest) {
		t.Fatalf("after the cut, deny list snapshots %v, want one naming the device", blocked)
	}
	if !blocked[0].AsOf.Equal(arT0.Add(10 * time.Second)) {
		t.Errorf("the deny list is as of %s, want the write's round", blocked[0].AsOf)
	}
	for _, kind := range []string{snapshot.KindWiFiLock, snapshot.KindDevices} {
		if len(got[kind]) != 1 {
			t.Errorf("after the cut: %d %s snapshots, want 1", len(got[kind]), kind)
		}
	}
	for _, kind := range []string{snapshot.KindSSIDs, snapshot.KindUsage} {
		if len(got[kind]) != 0 {
			t.Errorf("after the cut: a %s snapshot, which it does not change", kind)
		}
	}

	// A network renamed: the networks, not the Wi-Fi lists.
	w.queue(http.MethodPatch, "/api/wifi/ssids/DEV.WIFI.AP1", `{"name":"Maison"}`)
	got = w.at(20 * time.Second)
	if len(got[snapshot.KindSSIDs]) != 1 {
		t.Errorf("after a rename: %v, want the networks", keysOf(got))
	}
	if len(got[snapshot.KindWiFiBlocked]) != 0 || len(got[snapshot.KindUsage]) != 0 {
		t.Errorf("after a rename: %v, want neither the deny list nor the consumption", keysOf(got))
	}
}

// A box that cannot reserve its Wi-Fi nor cut a device from it says so in
// its snapshot, an empty body: the app shows « pas sur cette box » without
// asking the box through a command.
func TestSnapshots_WhatTheBoxCannotIsPushedEmpty(t *testing.T) {
	w := newKindsWorld(t, &kindsBox{cannot: true})
	got := w.at(0)
	for _, kind := range []string{snapshot.KindWiFiLock, snapshot.KindWiFiBlocked} {
		snaps := got[kind]
		if len(snaps) != 1 {
			t.Fatalf("%s: %d snapshots, want one saying the box cannot", kind, len(snaps))
		}
		if b := string(snaps[0].Body); b != "" && b != "null" {
			t.Errorf("%s: body %s, want empty", kind, b)
		}
	}
	// And it is not taken for a failure retried every round.
	if got := w.at(10 * time.Second); len(got[snapshot.KindWiFiLock])+len(got[snapshot.KindWiFiBlocked]) != 0 {
		t.Errorf("after 10 s: %v, the empty snapshots were retried", keysOf(got))
	}
}

func keysOf(m map[string][]trust.Snapshot) []string {
	out := []string{}
	for k, v := range m {
		for range v {
			out = append(out, k)
		}
	}
	return out
}
