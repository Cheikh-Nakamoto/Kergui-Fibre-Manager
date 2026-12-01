package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/discovery"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/catalog"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/vendor"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
)

// Issue #142. `kergui serve` was given no reserved Wi-Fi: on a PC relay
// every /api/wifi/lock route answered 501, so its heartbeat said nothing of
// the reserved Wi-Fi, the add window the owner signed was never closed again
// at its deadline, and WhatsApp « OK » during that window failed. It now
// serves the phone's use case (RFC-007 D9, #109, #132), with the same
// guards: no Wi-Fi write until the box model's wifi_lock_write is validated,
// and never a list rebuilt from approvals it does not keep.
//
// `kergui serve --hub` runs for real against the F6600P mock and a fake hub;
// the relay's clock is a fake one, and so is the use case's.

const (
	pcTenant   = "tenant-pc"
	pcAgent    = "agent-pc"
	pcPin      = "ab12cd34ef"
	pcRelayIP  = "192.168.1.44"
	pcRelayMAC = "02:aa:cc:00:00:44" // the PC relay itself
	pcHomeMAC  = "02:aa:cc:00:00:45" // a household device the owner's phone listed
	pcGuestMAC = "02:aa:cc:00:00:46" // a visitor's phone, joins during the window
	pcStranger = "02:aa:cc:00:00:99"
	pcAP1      = "DEV.WIFI.AP1"
	pcAP5      = "DEV.WIFI.AP5"
)

var pcT0 = time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)

// pcClock is the fake clock the relay and the use case share.
type pcClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *pcClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *pcClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// pcBeat is what a heartbeat says of the reserved Wi-Fi.
type pcBeat struct {
	WiFiLock          string `json:"wifiLock"`
	WiFiLockUntil     string `json:"wifiLockUntil"`
	WiFiLockFoundOpen string `json:"wifiLockFoundOpen"`
}

type pcCommand struct {
	ID       string              `json:"id"`
	Epoch    int64               `json:"epoch"`
	Envelope trust.SignedCommand `json:"envelope"`
	Body     []byte              `json:"body"`
}

// pcHub is the hub's /relay/v1 surface for one relay: the lease, the
// owner's bundle and policy, the commands it queues, and what the
// heartbeats and the results said.
type pcHub struct {
	mu        sync.Mutex
	bundle    trust.Signed[trust.Bundle]
	policy    trust.Signed[trust.Policy]
	policyVer uint64
	beats     []pcBeat
	queue     []pcCommand
	results   map[string]trust.Result
}

func (h *pcHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	switch k := r.Method + " " + r.URL.Path; {
	case k == "POST /relay/v1/heartbeat":
		var b pcBeat
		_ = json.NewDecoder(r.Body).Decode(&b)
		h.beats = append(h.beats, b)
		_ = json.NewEncoder(w).Encode(map[string]any{"lease": "active", "epoch": 1, "ttlSeconds": 60,
			"bundleVersion": 1, "policyVersion": h.policyVer})
	case k == "GET /relay/v1/trust":
		_ = json.NewEncoder(w).Encode(h.bundle)
	case k == "GET /relay/v1/policy":
		_ = json.NewEncoder(w).Encode(h.policy)
	case k == "GET /relay/v1/commands":
		if len(h.queue) > 0 {
			next := h.queue[0]
			h.queue = h.queue[1:]
			_ = json.NewEncoder(w).Encode(next)
			break
		}
		h.mu.Unlock()
		time.Sleep(20 * time.Millisecond) // the long poll, short
		w.WriteHeader(http.StatusNoContent)
		return
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/relay/v1/commands/") && strings.HasSuffix(r.URL.Path, "/result"):
		var signed trust.SignedResult
		_ = json.NewDecoder(r.Body).Decode(&signed)
		var res trust.Result
		_ = json.Unmarshal(signed.Payload, &res)
		h.results[strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/relay/v1/commands/"), "/result")] = res
		w.WriteHeader(http.StatusNoContent)
	case k == "POST /relay/v1/snapshots":
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
	h.mu.Unlock()
}

func (h *pcHub) last() (pcBeat, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.beats) == 0 {
		return pcBeat{}, 0
	}
	return h.beats[len(h.beats)-1], len(h.beats)
}

func (h *pcHub) result(id string) (trust.Result, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.results[id]
	return r, ok
}

type pcWorld struct {
	t       *testing.T
	box     *mockrouter.F6600P
	boxURL  string
	hub     *pcHub
	hubURL  string
	clock   *pcClock
	owner   *trust.Identity
	hubKey  *trust.Identity
	svc     *Services
	log     *recLogger
	app     *App
	addr    string
	version uint64
}

// newPCWorld is a PC relay's machine in front of the F6600P mock: the
// relay enrolled (its secrets in the vault), the box password stored, and a
// box model whose reserved-Wi-Fi writes are validated or not. The owner's
// phone reserved the Wi-Fi to the house, the household device in its list,
// and the networks are open now (an add window, or the box's own page). It
// did not know the relay's address: the relay is not in the list.
func newPCWorld(t *testing.T, verified bool) *pcWorld {
	t.Helper()
	gen := func() *trust.Identity {
		id, err := trust.Generate(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	w := &pcWorld{t: t, box: mockrouter.NewF6600P("admin", "admin"), clock: &pcClock{t: pcT0}, owner: gen(), hubKey: gen(),
		hub: &pcHub{results: map[string]trust.Result{}}, log: &recLogger{}}
	boxSrv := httptest.NewServer(w.box.Handler())
	t.Cleanup(boxSrv.Close)
	w.boxURL = boxSrv.URL
	w.box.Join(mockrouter.Station{MAC: pcRelayMAC, IP: pcRelayIP, AP: pcAP1})
	w.box.Join(mockrouter.Station{MAC: pcHomeMAC, IP: "192.168.1.45", AP: pcAP5})
	for _, ap := range []string{pcAP1, pcAP5} {
		w.box.AddWiFiRule(pcHomeMAC, ap, "maison")
		w.box.SetWiFiPolicy(ap, domain.WiFiModeDisabled)
	}

	relay := gen()
	b := trust.Bundle{
		TenantID: pcTenant, Version: 1, IssuedAt: pcT0, Owner: w.owner.Public(),
		Network: trust.Network{RouterPin: pcPin},
		Relays:  []trust.Relay{{AgentID: pcAgent, Kind: "pc", Keys: relay.Public()}},
	}
	if err := b.DelegateHubKey(w.hubKey.Public(), "WhatsApp"); err != nil {
		t.Fatal(err)
	}
	signed, err := trust.Sign(w.owner, trust.DomainBundle, b)
	if err != nil {
		t.Fatal(err)
	}
	w.hub.bundle = signed
	hubSrv := httptest.NewServer(w.hub)
	t.Cleanup(hubSrv.Close)
	w.hubURL = hubSrv.URL

	ctx := context.Background()
	vlt := &memVault{secrets: map[string][]byte{}}
	if err := vlt.Store(ctx, usecase.RouterID(w.boxURL), domain.Credentials{Username: "admin", Password: "admin"}); err != nil {
		t.Fatal(err)
	}
	if err := saveAgentState(ctx, vlt, agent.StateData{
		HubURL: w.hubURL, AgentID: pcAgent, TenantID: pcTenant, Token: "kga_test",
		Identity: relay.Marshal(), OwnerKey: w.owner.Public().SigningKey(),
	}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "kergui.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	factory := router.NewSharedFactory(catalog.New())
	disco := discovery.New(factory, w.clock)
	w.svc = &Services{
		List:     usecase.NewListDevices(factory, vlt, sqlite.NewDeviceRepo(db), vendor.New(nil), disco, w.clock, w.log),
		WiFiLock: usecase.NewWiFiLock(factory, vlt, disco, sqlite.NewWiFiLockRepo(db), w.clock, w.log),
		Factory:  factory,
		Logger:   w.log,
		Vault:    vlt,
	}
	w.app = &App{
		Build:   func(RuntimeConfig) (*Services, func() error, error) { return w.svc, nil, nil },
		Out:     io.Discard,
		Err:     &bytes.Buffer{},
		Version: "test",
		routeIP: func(string) domain.IP { return domain.IP{} }, // nothing here depends on the machine's network
		tuneRelay: func(c *agent.Config) {
			c.Clock = w.clock.Now
			c.Timings = agent.Timings{Heartbeat: 20 * time.Millisecond, LongPoll: 20 * time.Millisecond,
				SnapshotEvery: time.Minute, HubTimeout: 5 * time.Second}
			c.Router = func(context.Context) (string, error) { return pcPin, nil }
			c.Endpoints = func(context.Context) ([]domain.EndpointDoc, error) {
				return []domain.EndpointDoc{
					{Operation: "wifi_lock", Verified: verified},
					{Operation: "wifi_lock_write", Verified: verified},
				}, nil
			}
		},
	}
	return w
}

// sign is the owner's phone signing a new relay policy, which the relay
// picks up on its next heartbeat.
func (w *pcWorld) sign(edit func(*trust.Policy)) {
	w.t.Helper()
	w.version++
	p := trust.Policy{TenantID: pcTenant, Version: w.version, IssuedAt: w.clock.Now()}
	edit(&p)
	s, err := trust.Sign(w.owner, trust.DomainPolicy, p)
	if err != nil {
		w.t.Fatal(err)
	}
	w.hub.mu.Lock()
	w.hub.policy, w.hub.policyVer = s, w.version
	w.hub.mu.Unlock()
}

// serve runs `kergui serve --hub` until the test ends, and waits for its
// REST API.
func (w *pcWorld) serve() {
	w.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	w.addr = l.Addr().String()
	_ = l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	dir := w.t.TempDir()
	go func() {
		done <- w.app.Run(ctx, []string{"serve", "--router", w.boxURL, "--adapter", "zte_f6600p",
			"--addr", w.addr, "--hub", w.hubURL, "--relay-ip", pcRelayIP, "--meter-interval", "0",
			"--db", filepath.Join(dir, "unused.db"), "--log-file", filepath.Join(dir, "kergui.log")})
	}()
	w.t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			w.t.Error("kergui serve did not stop")
		}
	})
	w.eventually("the REST API listening", func() bool {
		resp, err := http.Get("http://" + w.addr + "/api/version")
		if err == nil {
			_ = resp.Body.Close()
		}
		return err == nil
	})
}

// get is a call on the LAN REST API `kergui serve` listens on.
func (w *pcWorld) get(path string) (int, map[string]any) {
	w.t.Helper()
	resp, err := http.Get("http://" + w.addr + path)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

// command is the hub queuing a command signed by id, and its result.
func (w *pcWorld) command(id *trust.Identity, method, path string) trust.Result {
	w.t.Helper()
	sc, err := trust.NewCommand(id, pcTenant, method, path, nil, w.clock.Now(), 30*time.Second)
	if err != nil {
		w.t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	w.hub.mu.Lock()
	w.hub.queue = append(w.hub.queue, pcCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc})
	w.hub.mu.Unlock()
	var res trust.Result
	w.eventually(method+" "+path+" answered", func() bool {
		var ok bool
		res, ok = w.hub.result(cmd.CmdID)
		return ok
	})
	return res
}

func (w *pcWorld) eventually(what string, cond func() bool) {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			b, n := w.hub.last()
			w.t.Fatalf("timed out waiting for %s (last of %d heartbeats: %+v)\njournal:\n%s",
				what, n, b, strings.Join(w.log.lines(), "\n"))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// reserved checks the networks are reserved to who: in Allow, admitting
// them, and nobody else.
func (w *pcWorld) reserved(who ...string) {
	w.t.Helper()
	for _, ap := range []string{pcAP1, pcAP5} {
		if mode := w.box.WiFiPolicy(ap); mode != domain.WiFiModeAllow {
			w.t.Fatalf("%s in %s, want Allow", ap, mode)
		}
		for _, mac := range who {
			if !w.box.Admits(ap, mac) {
				w.t.Errorf("%s refuses %s", ap, mac)
			}
		}
		if w.box.Admits(ap, pcStranger) {
			w.t.Errorf("%s admits a stranger", ap)
		}
	}
	if hz := w.box.WiFiHazards(); len(hz) != 0 {
		w.t.Fatalf("hazardous Wi-Fi writes: %v", hz)
	}
}

// The window the owner signed: the PC relay answers GET /api/wifi/lock,
// says « window » in its heartbeat, takes WhatsApp « OK » for a visitor who
// arrived during it, and at the deadline reserves the Wi-Fi again, itself
// first in the list, the household's rules kept.
func TestServe_PCRelayRunsTheSignedAddWindow(t *testing.T) {
	w := newPCWorld(t, true)
	until := pcT0.Add(5 * time.Minute)
	w.sign(func(p *trust.Policy) {
		p.WiFiWindow = &trust.WiFiWindow{Box: pcPin, APs: []string{pcAP1, pcAP5}, Start: pcT0, Until: until}
	})
	w.serve()

	status, body := w.get("/api/wifi/lock")
	if status != http.StatusOK || body["state"] != "open" {
		t.Fatalf("GET /api/wifi/lock = %d %v, want 200 and the box's networks open", status, body)
	}
	// The PC keeps no approvals: it never builds the list, preview or not.
	writes := w.box.WiFiWrites()
	for _, req := range []string{`{"preview":true}`, `{}`} {
		resp, err := http.Post("http://"+w.addr+"/api/wifi/lock/close", "application/json", strings.NewReader(req))
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotImplemented {
			t.Fatalf("POST /api/wifi/lock/close %s = %d, want 501", req, resp.StatusCode)
		}
	}
	if got := w.box.WiFiWrites(); got != writes {
		t.Fatalf("%d Wi-Fi write(s) by a close on the PC", got-writes)
	}
	w.eventually("a heartbeat saying window until the deadline", func() bool {
		b, _ := w.hub.last()
		return b.WiFiLock == agent.LockWindow && b.WiFiLockUntil == until.Format(time.RFC3339)
	})

	// A visitor joins during the window; « OK » on WhatsApp lets them in.
	w.clock.set(pcT0.Add(30 * time.Second)) // inside the window and the 60 s lease
	w.box.Join(mockrouter.Station{MAC: pcGuestMAC, IP: "192.168.1.46", AP: pcAP1})
	if res := w.command(w.hubKey, http.MethodPut, "/api/approvals/"+pcGuestMAC); res.Status != http.StatusOK {
		t.Fatalf("WhatsApp « OK » during the window = %d %s", res.Status, res.Body)
	}
	if mode := w.box.WiFiPolicy(pcAP1); mode != domain.WiFiModeDisabled {
		t.Fatalf("%s in %s after « OK », want the window still open", pcAP1, mode)
	}

	w.clock.set(until.Add(time.Second))
	w.eventually("the Wi-Fi reserved again at the deadline", func() bool {
		return w.box.WiFiPolicy(pcAP1) == domain.WiFiModeAllow && w.box.WiFiPolicy(pcAP5) == domain.WiFiModeAllow
	})
	w.reserved(pcRelayMAC, pcHomeMAC, pcGuestMAC)
	w.eventually("a heartbeat saying closed", func() bool {
		b, _ := w.hub.last()
		return b.WiFiLock == agent.LockClosed && b.WiFiLockUntil == ""
	})
	if status, body := w.get("/api/wifi/lock"); status != http.StatusOK || body["state"] != "closed" {
		t.Fatalf("GET /api/wifi/lock after the deadline = %d %v, want closed", status, body)
	}
}

// The box model's writes not validated (the live F6600P today): the relay
// reads and reports the window, writes nothing at its deadline, and keeps
// saying window, which is how the hub tells « Votre Wi-Fi est resté
// ouvert ».
func TestServe_PCRelayWritesNothingUntilTheBoxModelIsValidated(t *testing.T) {
	w := newPCWorld(t, false)
	until := pcT0.Add(5 * time.Minute)
	w.sign(func(p *trust.Policy) {
		p.WiFiWindow = &trust.WiFiWindow{Box: pcPin, APs: []string{pcAP1, pcAP5}, Start: pcT0, Until: until}
	})
	w.serve()
	w.eventually("a heartbeat saying window", func() bool {
		b, _ := w.hub.last()
		return b.WiFiLock == agent.LockWindow
	})
	writes := w.box.WiFiWrites()

	w.clock.set(until.Add(time.Second))
	w.eventually("the relay saying it leaves the Wi-Fi open", func() bool {
		return w.log.has("warn", "writes are not validated")
	})
	_, n := w.hub.last()
	w.eventually("more heartbeats", func() bool { _, m := w.hub.last(); return m >= n+3 })
	if b, _ := w.hub.last(); b.WiFiLock != agent.LockWindow || b.WiFiLockUntil != until.Format(time.RFC3339) {
		t.Fatalf("heartbeat past the deadline = %+v, want window until %s", b, until)
	}
	if got := w.box.WiFiWrites(); got != writes {
		t.Fatalf("%d Wi-Fi write(s) on an unvalidated box model", got-writes)
	}
	if mode := w.box.WiFiPolicy(pcAP1); mode != domain.WiFiModeDisabled {
		t.Fatalf("%s in %s, want left open", pcAP1, mode)
	}
}

// #132 on a PC relay: the household's wish the owner signed reaches the
// relay's core (POST /api/wifi/lock/adopt), the reserved Wi-Fi found open
// outside Kergui is in the heartbeat (wifiLockFoundOpen), and WhatsApp
// « REFERMER » (POST /api/wifi/lock/close, signed by the hub's key) reserves
// it again through POST /api/wifi/lock/reserve-again: the box's rules kept,
// the relay first in them.
func TestServe_PCRelayTellsTheWiFiFoundOpenAndReservesItAgain(t *testing.T) {
	w := newPCWorld(t, true)
	w.sign(func(p *trust.Policy) {
		p.WiFiIntent = &trust.WiFiIntent{Box: pcPin, Reserved: true, HouseholdAPs: []string{pcAP1, pcAP5},
			Since: pcT0.Add(-time.Hour)}
	})
	w.serve()

	w.eventually("a heartbeat saying the Wi-Fi was found open", func() bool {
		b, _ := w.hub.last()
		return b.WiFiLock == agent.LockOpen && b.WiFiLockFoundOpen != ""
	})
	if status, body := w.get("/api/wifi/lock"); status != http.StatusOK || body["found_open"] != true {
		t.Fatalf("GET /api/wifi/lock = %d %v, want found open", status, body)
	}

	res := w.command(w.hubKey, http.MethodPost, trust.PathWiFiLockClose)
	var out struct {
		Reserved bool `json:"reserved"`
	}
	if res.Status != http.StatusOK || json.Unmarshal(res.Body, &out) != nil || !out.Reserved {
		t.Fatalf("WhatsApp « REFERMER » = %d %s, want reserved", res.Status, res.Body)
	}
	w.reserved(pcRelayMAC, pcHomeMAC)
	w.eventually("a heartbeat saying closed, nothing found open", func() bool {
		b, _ := w.hub.last()
		return b.WiFiLock == agent.LockClosed && b.WiFiLockFoundOpen == ""
	})
}
