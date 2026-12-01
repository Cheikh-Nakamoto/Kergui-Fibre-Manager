package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/ztef6600p"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Issue #137. A PC relay started without --relay-ip evicted the owner's
// phone at home instead of yielding to it (#94): the yield policy only
// yields when it knows its own LAN address. `kergui serve` now finds it
// itself, as the phone relay does: the address the system routes the box
// through. Against the F6600P mock in its parking mode; the route lookup is
// a fake, so nothing here depends on the machine's network.

// ownerAtHome is how the box names the owner's phone at home.
const ownerAtHome = "192.168.1.11(user)"

type relayWorld struct {
	t      *testing.T
	box    *mockrouter.F6600P
	boxURL string
	hubURL string
	svc    *Services
	log    *recLogger
	stderr *bytes.Buffer
	routed []string // the box URLs the route lookup was asked about
}

func newRelayWorld(t *testing.T) *relayWorld {
	t.Helper()
	w := &relayWorld{t: t, box: mockrouter.NewF6600P("admin", "admin"), log: &recLogger{}, stderr: &bytes.Buffer{}}
	w.box.EnableParking()
	boxSrv := httptest.NewServer(w.box.Handler())
	t.Cleanup(boxSrv.Close)
	w.boxURL = boxSrv.URL
	// The hub is out of scope: the relay keeps retrying it in the background.
	hubSrv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		http.Error(rw, "down for the test", http.StatusServiceUnavailable)
	}))
	t.Cleanup(hubSrv.Close)
	w.hubURL = hubSrv.URL

	gen := func() *trust.Identity {
		id, err := trust.Generate(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	vlt := &memVault{secrets: map[string][]byte{}}
	if err := saveAgentState(context.Background(), vlt, agent.StateData{
		HubURL: w.hubURL, AgentID: "agent-pc", TenantID: "tenant-1", Token: "kga_test",
		Identity: gen().Marshal(), OwnerKey: gen().Public().SigningKey(),
	}); err != nil {
		t.Fatal(err)
	}
	w.svc = &Services{Vault: vlt, Logger: w.log}
	return w
}

// start runs the relay as `kergui serve --hub` does, with relayIP as the
// --relay-ip flag and route as the machine's route to the box.
func (w *relayWorld) start(relayIP string, route string) *agent.Yield {
	w.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w.t.Cleanup(cancel)
	a := &App{Err: w.stderr, Version: "test", routeIP: func(baseURL string) domain.IP {
		w.routed = append(w.routed, baseURL)
		if route == "" {
			return domain.IP{}
		}
		ip, err := domain.ParseIP(route)
		if err != nil {
			w.t.Fatal(err)
		}
		return ip
	}}
	y := agent.NewYield()
	cfg := RuntimeConfig{Router: w.boxURL, Timeout: 5 * time.Second}
	if err := a.startRelay(ctx, w.svc, http.NotFoundHandler(), cfg, w.hubURL, "", relayIP, y); err != nil {
		w.t.Fatal(err)
	}
	return y
}

// relayLogsIn logs in to the box with the relay's policy, as each relay
// call does.
func (w *relayWorld) relayLogsIn(y *agent.Yield) error {
	w.t.Helper()
	gw, err := ztef6600p.New(w.boxURL, port.RouterOptions{Preempt: y.AllowPreempt})
	if err != nil {
		w.t.Fatal(err)
	}
	return gw.Login(context.Background(), domain.Credentials{Username: "admin", Password: "admin"})
}

func TestServeRelay_WithoutRelayIPFindsItsLANAddressAndYieldsToTheOwner(t *testing.T) {
	w := newRelayWorld(t)
	// The mock names a client by its address: the relay is 127.0.0.1 there,
	// which is what the route to the box gives.
	y := w.start("", "127.0.0.1")

	if len(w.routed) != 1 || w.routed[0] != w.boxURL {
		t.Fatalf("route lookups = %v, want one, towards the box %s", w.routed, w.boxURL)
	}
	if !w.log.has("info", "LAN address 127.0.0.1") {
		t.Fatalf("the detected LAN address is not logged: %v", w.log.lines())
	}

	// The owner comes home and takes the box: the relay yields to them.
	w.box.HoldSession(ownerAtHome)
	preempts := w.box.Preempts()
	if err := w.relayLogsIn(y); !errors.Is(err, domain.ErrSessionHeld) {
		t.Fatalf("relay login beside the owner = %v, want ErrSessionHeld", err)
	}
	if w.box.Holder() != ownerAtHome || w.box.Preempts() != preempts {
		t.Fatalf("box held by %q after %d preempts: the relay chased the owner's phone",
			w.box.Holder(), w.box.Preempts()-preempts)
	}
	if paused, holder := y.Paused(); !paused || holder != ownerAtHome {
		t.Fatalf("Paused() = %v %q, want paused for the owner", paused, holder)
	}
}

func TestServeRelay_WithoutRelayIPStillEvictsItsOwnStaleSession(t *testing.T) {
	w := newRelayWorld(t)
	y := w.start("", "127.0.0.1")

	// A session the relay left open, named with its own address: taken over.
	w.box.HoldSession("127.0.0.1(user)")
	if err := w.relayLogsIn(y); err != nil {
		t.Fatalf("relay login over its own stale session = %v, want it taken over", err)
	}
	if paused, _ := y.Paused(); paused {
		t.Fatal("the relay paused for its own session")
	}
}

func TestServeRelay_RelayIPFlagWinsOverDetection(t *testing.T) {
	w := newRelayWorld(t)
	y := w.start("192.168.1.44", "127.0.0.1")

	if len(w.routed) != 0 {
		t.Fatalf("route lookups = %v with --relay-ip given, want none", w.routed)
	}
	// The flag is the relay's address: a session named 192.168.1.44 is its own.
	if !y.AllowPreempt("192.168.1.44(user)") {
		t.Fatal("the relay yields to its own --relay-ip session")
	}
	if y.AllowPreempt(ownerAtHome) {
		t.Fatal("the relay chases the owner's phone with --relay-ip given")
	}
}

func TestServeRelay_LANAddressNotFoundIsSaidAtStartup(t *testing.T) {
	w := newRelayWorld(t)
	y := w.start("", "")

	for _, out := range []string{w.stderr.String(), strings.Join(w.log.lines(), "\n")} {
		if !strings.Contains(out, "--relay-ip") {
			t.Fatalf("startup does not say the LAN address is unknown and how to give it:\n%s", out)
		}
	}
	if !w.log.has("warn", "--relay-ip") {
		t.Fatalf("no warning logged: %v", w.log.lines())
	}
	// Without its address it keeps the old behaviour (it cannot tell its own
	// session from the owner's), but now it has said so.
	if !y.AllowPreempt(ownerAtHome) {
		t.Fatal("a relay without its LAN address must keep evicting, or it locks itself out")
	}
}

// memVault is an in-memory SecretVault.
type memVault struct {
	mu      sync.Mutex
	secrets map[string][]byte
	creds   map[string]domain.Credentials
}

func (v *memVault) Store(_ context.Context, id string, c domain.Credentials) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.creds == nil {
		v.creds = map[string]domain.Credentials{}
	}
	v.creds[id] = c
	return nil
}

func (v *memVault) Load(_ context.Context, id string) (domain.Credentials, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	c, ok := v.creds[id]
	return c, ok, nil
}

func (v *memVault) Delete(_ context.Context, id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.creds, id)
	return nil
}

func (v *memVault) StoreSecret(_ context.Context, id string, s []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.secrets[id] = append([]byte(nil), s...)
	return nil
}

func (v *memVault) LoadSecret(_ context.Context, id string) ([]byte, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	s, ok := v.secrets[id]
	return s, ok, nil
}

// recLogger records what is logged, by level.
type recLogger struct {
	mu  sync.Mutex
	got []string
}

func (l *recLogger) add(level, format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, level+": "+fmt.Sprintf(format, args...))
}

func (l *recLogger) Debugf(f string, a ...any) { l.add("debug", f, a...) }
func (l *recLogger) Infof(f string, a ...any)  { l.add("info", f, a...) }
func (l *recLogger) Warnf(f string, a ...any)  { l.add("warn", f, a...) }
func (l *recLogger) Errorf(f string, a ...any) { l.add("error", f, a...) }

func (l *recLogger) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.got...)
}

func (l *recLogger) has(level, sub string) bool {
	for _, s := range l.lines() {
		if strings.HasPrefix(s, level+": ") && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// Issue #158. While the relay is paused for the owner at home, the metering
// loop reads nothing from the box (no inventory, no sample) and logs nothing.
func TestRunMeter_PausedRelayDoesNotReadTheBoxNorLog(t *testing.T) {
	w := newRelayWorld(t)
	y := w.start("", "127.0.0.1")
	w.box.HoldSession(ownerAtHome)
	if err := w.relayLogsIn(y); !errors.Is(err, domain.ErrSessionHeld) {
		t.Fatalf("relay login beside the owner = %v, want ErrSessionHeld", err)
	}
	if paused, _ := y.Paused(); !paused {
		t.Fatal("the relay is not paused")
	}
	logins := w.box.Logins()
	// svc.List and svc.Meter are nil: a round that reached them would panic.
	a := &App{Err: w.stderr, Version: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runMeter(ctx, &Services{Logger: w.log}, usecase.MACFilterInput{}, usecase.ListDevicesInput{}, 5*time.Millisecond, y)
	}()
	time.Sleep(60 * time.Millisecond) // about ten rounds
	cancel()
	<-done
	if w.box.Logins() != logins {
		t.Fatalf("the paused relay logged in to the box %d time(s) for metering", w.box.Logins()-logins)
	}
	for _, l := range w.log.lines() {
		if strings.Contains(l, "metering") || strings.HasPrefix(l, "error") {
			t.Fatalf("a paused metering loop logged %q", l)
		}
	}
}
