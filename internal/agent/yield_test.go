package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/ztef6600p"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Issue #94, « proprio prioritaire »: the owner's phone at home takes the
// box's single session; the relay yields without going offline, does not
// take the box back while the owner holds it, and takes it back once the
// owner is away. Against the F6600P mock in its parking mode, which names
// the session that holds the box exactly as the real one does.

// ownerPhone is how the box names the owner's phone at home. The relay is
// 127.0.0.1 here: the mock names a session by the client's address.
const (
	ownerPhone = "192.168.1.17(user)"
	yieldLANIP = "127.0.0.1"
)

type yieldWorld struct {
	t      *testing.T
	owner  *trust.Identity
	member *trust.Identity
	box    *mockrouter.F6600P
	clock  *arClock
	hub    *fakeHub
	agent  *Agent
	// calls is every request that reached the box's API (batch_test.go).
	calls []string
}

// boxAPI stands in for the in-memory API: like it, each call builds the
// adapter afresh and logs in, with the relay's Preempt policy. It serves the
// device list, the Wi-Fi deny list and a block.
func boxAPI(boxURL string, y *Yield) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var op func(ctx context.Context, gw *ztef6600p.Gateway) (any, error)
		switch p := r.URL.Path; {
		case r.Method == http.MethodGet && p == "/api/devices":
			op = func(ctx context.Context, gw *ztef6600p.Gateway) (any, error) { return gw.Devices(ctx) }
		case r.Method == http.MethodGet && p == "/api/wifi/blocked":
			op = func(ctx context.Context, gw *ztef6600p.Gateway) (any, error) {
				macs, err := gw.WiFiBlockedMACs(ctx)
				list := []string{}
				for _, m := range macs {
					list = append(list, m.String())
				}
				return list, err
			}
		case r.Method == http.MethodGet && p == "/api/filter":
			// A read no snapshot makes (#151): only the login touches the box.
			op = func(context.Context, *ztef6600p.Gateway) (any, error) { return map[string]bool{"enabled": true}, nil }
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/api/devices/") && strings.HasSuffix(p, "/block"):
			op = func(ctx context.Context, gw *ztef6600p.Gateway) (any, error) {
				mac, err := domain.ParseMAC(strings.TrimSuffix(strings.TrimPrefix(p, "/api/devices/"), "/block"))
				if err == nil {
					err = gw.Block(ctx, mac)
				}
				return map[string]bool{"blocked": true}, err
			}
		default:
			http.Error(rw, "not implemented", http.StatusNotImplemented)
			return
		}
		gw, err := ztef6600p.New(boxURL, port.RouterOptions{Preempt: y.AllowPreempt})
		if err == nil {
			err = gw.Login(r.Context(), domain.Credentials{Username: "admin", Password: "admin"})
		}
		var out any
		if err == nil {
			out, err = op(r.Context(), gw)
		}
		switch {
		case errors.Is(err, domain.ErrSessionHeld):
			http.Error(rw, err.Error(), http.StatusServiceUnavailable)
		case err != nil:
			http.Error(rw, err.Error(), http.StatusBadGateway)
		default:
			_ = json.NewEncoder(rw).Encode(out)
		}
	})
}

func newYieldWorld(t *testing.T) *yieldWorld {
	t.Helper()
	return newYieldWorldOn(t, boxAPI)
}

// newYieldWorldOn is newYieldWorld on another stand-in for the in-memory API.
func newYieldWorldOn(t *testing.T, api func(boxURL string, y *Yield) http.Handler) *yieldWorld {
	t.Helper()
	gen := func() *trust.Identity {
		id, err := trust.Generate(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	relay := gen()
	w := &yieldWorld{t: t, owner: gen(), member: gen(), box: mockrouter.NewF6600P("admin", "admin"),
		clock: &arClock{t: arT0}, hub: &fakeHub{}}
	w.box.EnableParking()
	boxSrv := httptest.NewServer(w.box.Handler())
	t.Cleanup(boxSrv.Close)

	b := trust.Bundle{
		TenantID: arTenant, Version: 1, IssuedAt: arT0, Owner: w.owner.Public(),
		Relays: []trust.Relay{{AgentID: arAgent, Kind: "phone", Keys: relay.Public()}},
	}
	if err := b.Delegate(w.member.Public(), trust.ScopeControl, "Awa", arT0); err != nil {
		t.Fatal(err)
	}
	s, err := trust.Sign(w.owner, trust.DomainBundle, b)
	if err != nil {
		t.Fatal(err)
	}
	w.hub.bundle = s
	hubSrv := httptest.NewServer(w.hub)
	t.Cleanup(hubSrv.Close)

	y := NewYield()
	ag, err := New(Config{
		HubURL: hubSrv.URL, Handler: w.recording(api(boxSrv.URL, y)), Yield: y,
		State: &MemoryState{Data: StateData{
			HubURL: hubSrv.URL, AgentID: arAgent, TenantID: arTenant, Token: "kga_test",
			Identity: relay.Marshal(), OwnerKey: w.owner.Public().SigningKey(),
		}},
		LANIP: yieldLANIP,
		Clock: w.clock.now,
		Timings: Timings{Heartbeat: time.Second, LongPoll: time.Millisecond, SnapshotEvery: time.Second,
			HubTimeout: 5 * time.Second, YieldBackoff: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	w.agent = ag
	w.round() // takes the lease and logs in for its first snapshot
	if got := w.box.Holder(); got != yieldLANIP+"(user)" {
		t.Fatalf("after the first round the box is held by %q, want the relay", got)
	}
	return w
}

// recording notes each request reaching the box's API, the relay's own
// rounds included.
func (w *yieldWorld) recording(api http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.hub.mu.Lock()
		w.calls = append(w.calls, r.Method+" "+r.URL.Path)
		w.hub.mu.Unlock()
		api.ServeHTTP(rw, r)
	})
}

// round lets a snapshot come due and runs one turn of the relay's loop.
func (w *yieldWorld) round() {
	w.clock.set(w.clock.now().Add(2 * time.Second))
	w.agent.tick(context.Background())
}

func (w *yieldWorld) lastPaused() bool {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return w.hub.paused[len(w.hub.paused)-1]
}

// send is the hub handing the relay a command signed by who.
func (w *yieldWorld) send(who *trust.Identity, method, path string) (int, string) {
	w.t.Helper()
	res := w.sendSigned(who, method, path)
	return res.Status, string(res.Body)
}

// sendSigned runs a command as serveOne does and opens the result the relay
// signed: what the hub, and then the owner's phone, receive.
func (w *yieldWorld) sendSigned(who *trust.Identity, method, path string) trust.Result {
	w.t.Helper()
	sc, err := trust.NewCommand(who, arTenant, method, path, nil, w.clock.now(), 30*time.Second)
	if err != nil {
		w.t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	q := &queuedCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc}
	signed, err := w.agent.signResult(q, w.agent.execute(context.Background(), q))
	if err != nil {
		w.t.Fatal(err)
	}
	res, err := w.agent.verifier.VerifyResult(signed, cmd.CmdID)
	if err != nil {
		w.t.Fatalf("the relay's result does not verify: %v", err)
	}
	return res
}

func TestYield_PreemptedRelayPausesInsteadOfGoingOffline(t *testing.T) {
	w := newYieldWorld(t)

	// The owner comes home: their app takes the box.
	w.box.HoldSession(ownerPhone)
	preempts := w.box.Preempts()
	w.round()

	st := w.agent.Status()
	if st.State != StatusPaused || !strings.Contains(st.Reason, ownerPhone) {
		t.Fatalf("status = %+v, want paused, naming the owner's session", st)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("box held by %q after %d preempts: the relay took the owner's session", w.box.Holder(), w.box.Preempts()-preempts)
	}

	// While the owner holds it, the relay keeps beating (paused, not
	// offline), and never logs in beside them again, let alone preempts.
	logins := w.box.Logins()
	for range 10 {
		w.round()
		if st := w.agent.Status(); st.State != StatusPaused {
			t.Fatalf("status = %+v during the owner's session, want paused", st)
		}
		if !w.lastPaused() {
			t.Fatal("the heartbeat does not tell the hub the relay is paused")
		}
	}
	if w.box.Logins() != logins || w.box.Preempts() != preempts || w.box.Holder() != ownerPhone {
		t.Fatalf("the paused relay touched the box: %d logins, %d preempts, holder %q",
			w.box.Logins()-logins, w.box.Preempts()-preempts, w.box.Holder())
	}
	if !w.agent.active {
		t.Fatal("the paused relay gave up its lease: another relay would take the box from the owner")
	}
}

func TestYield_MemberCommandWaitsWhileTheOwnerIsHome(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()

	logins := w.box.Logins()
	status, body := w.send(w.member, "GET", "/api/devices")
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "owner_at_home") {
		t.Fatalf("member command while paused = %d %s, want 503 owner_at_home", status, body)
	}
	if w.box.Logins() != logins || w.box.Holder() != ownerPhone {
		t.Fatal("a member's command reached the box while the owner holds it")
	}
}

// Issue #144: the owner's read reaching a relay that yielded does not mean
// the owner is away (the app can switch to the relay by mistake while the
// phone is at home). The relay answers it from what it last read, dated,
// and leaves the owner's session alone: no ping-pong.
func TestYield_OwnerReadWhileYieldedIsServedFromTheSnapshot(t *testing.T) {
	w := newYieldWorld(t)
	readAt := w.clock.now() // the first round read the device list
	w.box.HoldSession(ownerPhone)
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}

	preempts, logins := w.box.Preempts(), w.box.Logins()
	for range 3 {
		res := w.sendSigned(w.owner, "GET", "/api/devices")
		if res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot || !res.AsOf.Equal(readAt) {
			t.Fatalf("owner read while paused = %d served_from %q as_of %s, want 200 from the snapshot as of %s",
				res.Status, res.ServedFrom, res.AsOf, readAt)
		}
		var devices []map[string]any
		if err := json.Unmarshal(res.Body, &devices); err != nil || len(devices) == 0 {
			t.Fatalf("snapshot body = %s (%v), want the device list", res.Body, err)
		}
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts || w.box.Logins() != logins {
		t.Fatalf("the owner's read touched the box: holder %q, %d preempts, %d logins",
			w.box.Holder(), w.box.Preempts()-preempts, w.box.Logins()-logins)
	}
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status after the owner's reads = %+v, want still paused", st)
	}
}

// The relay has not noticed the owner yet: the owner's read finds the
// owner's session on the box, yields instead of evicting it, and answers
// from the snapshot rather than with an error.
func TestYield_OwnerReadFindingTheOwnerOnTheBoxYields(t *testing.T) {
	w := newYieldWorld(t)
	readAt := w.clock.now()
	w.box.HoldSession(ownerPhone)
	preempts := w.box.Preempts()

	res := w.sendSigned(w.owner, "GET", "/api/devices")
	if res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot || !res.AsOf.Equal(readAt) {
		t.Fatalf("owner read = %d %q %s %s, want 200 from the snapshot", res.Status, res.ServedFrom, res.AsOf, res.Body)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("box held by %q after %d preempts: the owner's read evicted the owner", w.box.Holder(), w.box.Preempts()-preempts)
	}
	if paused, _ := w.agent.yield.Paused(); !paused {
		t.Fatal("the relay found the owner on the box and did not pause")
	}
}

// A read the relay never made has no snapshot: it looks once (a login that
// evicts nobody) and, the owner still there, says the owner is at home.
func TestYield_OwnerReadWithoutASnapshotSaysTheOwnerIsHome(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()

	preempts := w.box.Preempts()
	// The filter: no snapshot of the relay's own reads it (#151).
	status, body := w.send(w.owner, "GET", "/api/filter")
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "owner_at_home") {
		t.Fatalf("owner read with no snapshot = %d %s, want 503 owner_at_home", status, body)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("box held by %q after %d preempts", w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// A write must apply: the owner's write takes the box back at once,
// whatever holds it (#94, kept by #144).
func TestYield_OwnerWriteTakesTheBoxBack(t *testing.T) {
	const mac = "aa:bb:cc:00:44:01"
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()

	before := w.box.Preempts()
	status, body := w.send(w.owner, "POST", "/api/devices/"+mac+"/block")
	if status != http.StatusOK {
		t.Fatalf("owner write = %d %s, want 200", status, body)
	}
	if !w.box.Blocked(mac) {
		t.Fatal("the owner's write was not applied on the box")
	}
	// The first call evicts the owner's session; the write's other calls
	// (its guards' reads) each evict the relay's own previous one.
	if n := w.box.Preempts() - before; w.box.Holder() != yieldLANIP+"(user)" || n < 1 {
		t.Fatalf("box held by %q after %d preempts, want the relay", w.box.Holder(), n)
	}
	w.round()
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status after the owner's write = %+v, want active", st)
	}
	if w.lastPaused() {
		t.Fatal("the heartbeat still says paused")
	}
}

// The owner really left: their session is gone from the box. An owner read
// waiting on the relay makes it look again well before the backoff (half a
// minute at most), finds the box free and answers from the box, fresh.
func TestYield_OwnerReadOnceTheOwnerIsGoneIsFresh(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()
	w.box.DropSession()

	// Within the half minute, still the snapshot: no login per read.
	logins := w.box.Logins()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.ServedFrom != trust.ServedFromSnapshot {
		t.Fatalf("read right after the pause served_from %q, want the snapshot", res.ServedFrom)
	}
	if w.box.Logins() != logins {
		t.Fatal("the paused relay logged in for a read it could answer from the snapshot")
	}

	w.clock.set(w.clock.now().Add(DefaultOwnerLook))
	preempts := w.box.Preempts()
	res := w.sendSigned(w.owner, "GET", "/api/devices")
	if res.Status != http.StatusOK || res.ServedFrom != "" || !res.AsOf.IsZero() {
		t.Fatalf("owner read once the owner is gone = %d served_from %q as_of %s, want 200 from the box",
			res.Status, res.ServedFrom, res.AsOf)
	}
	if w.box.Logins() == logins || w.box.Preempts() != preempts || w.box.Holder() != yieldLANIP+"(user)" {
		t.Fatalf("the read did not reach the box: %d logins, %d preempts, holder %q",
			w.box.Logins()-logins, w.box.Preempts()-preempts, w.box.Holder())
	}
	if paused, _ := w.agent.yield.Paused(); paused {
		t.Fatal("the relay found the box free and stays paused")
	}
	w.round()
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status = %+v once the owner is gone, want active", st)
	}
}

// The owner still at home: a look at most every half minute, one login that
// evicts nobody, and the snapshot again.
func TestYield_OwnerReadsLookAtTheBoxAtMostEveryHalfMinute(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()

	preempts := w.box.Preempts()
	w.clock.set(w.clock.now().Add(DefaultOwnerLook))
	logins := w.box.Logins()
	for range 3 {
		if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot {
			t.Fatalf("owner read = %d served_from %q, want the snapshot", res.Status, res.ServedFrom)
		}
	}
	if n := w.box.Logins() - logins; n != 1 || w.box.Preempts() != preempts || w.box.Holder() != ownerPhone {
		t.Fatalf("three reads cost %d logins and %d preempts, holder %q; want one look, no preempt",
			n, w.box.Preempts()-preempts, w.box.Holder())
	}
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}
}

func TestYield_TakesTheBoxBackAfterTheBackoffOnceTheOwnerIsGone(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	preempts := w.box.Preempts()
	w.round()

	// The owner is still there when the backoff runs out: one login to
	// look, no preempt, and the relay pauses again.
	w.clock.set(w.clock.now().Add(time.Minute))
	logins := w.box.Logins()
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v with the owner still home, want paused", st)
	}
	if n := w.box.Logins() - logins; n != 1 || w.box.Preempts() != preempts || w.box.Holder() != ownerPhone {
		t.Fatalf("looking again cost %d logins and %d preempts, holder %q", n, w.box.Preempts()-preempts, w.box.Holder())
	}

	// The owner's session ended on the box (they left, it timed out): after
	// the next backoff the relay is back on the box.
	w.box.DropSession()
	w.clock.set(w.clock.now().Add(time.Minute))
	w.round()
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status = %+v once the owner is gone, want active", st)
	}
	if w.box.Holder() != yieldLANIP+"(user)" {
		t.Fatalf("box held by %q, want the relay back on it", w.box.Holder())
	}
}

func TestYield_RelayStillEvictsItsOwnStaleSession(t *testing.T) {
	w := newYieldWorld(t)
	// Every call logs in again and nothing logs out: the box parks each new
	// login behind the relay's previous one, which the relay must evict.
	before := w.box.Preempts()
	for range 3 {
		w.round()
	}
	if w.box.Preempts() <= before {
		t.Fatal("the relay did not evict its own previous session")
	}
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status = %+v, want active", st)
	}
}

func TestYield_PolicyOnLabels(t *testing.T) {
	clock := &arClock{t: arT0}
	y := NewYield()
	y.setup("192.168.1.5", clock.now, time.Minute, nil)
	for _, c := range []struct {
		holder string
		want   bool
	}{
		{"192.168.1.5(user)", true},   // its own stale session
		{"unknown", true},             // nothing to go by: the old behaviour
		{"", true},                    //
		{"192.168.1.17(user)", false}, // somebody else: the owner at home
	} {
		if got := y.AllowPreempt(c.holder); got != c.want {
			t.Errorf("AllowPreempt(%q) = %v, want %v", c.holder, got, c.want)
		}
	}
	if paused, holder := y.Paused(); !paused || holder != "192.168.1.17(user)" {
		t.Fatalf("Paused() = %v %q after yielding", paused, holder)
	}
	clock.set(arT0.Add(time.Minute))
	if paused, _ := y.Paused(); paused {
		t.Fatal("still paused after the backoff")
	}

	// A relay that does not know its own address never yields: it could not
	// tell its own session from the owner's and would lock itself out.
	blind := NewYield()
	blind.setup("", clock.now, time.Minute, nil)
	if !blind.AllowPreempt("192.168.1.17(user)") {
		t.Fatal("a relay without its own address yielded")
	}
	// Nil (no relay running) is the owner's app: it always takes the box.
	var none *Yield
	if !none.AllowPreempt("192.168.1.5(user)") {
		t.Fatal("a nil policy yielded")
	}
}

// logRec records what the relay logs, by level.
type logRec struct {
	mu  sync.Mutex
	got []string
}

func (l *logRec) add(level, f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, level+": "+fmt.Sprintf(f, a...))
}
func (l *logRec) Debugf(f string, a ...any) { l.add("debug", f, a...) }
func (l *logRec) Infof(f string, a ...any)  { l.add("info", f, a...) }
func (l *logRec) Warnf(f string, a ...any)  { l.add("warn", f, a...) }
func (l *logRec) Errorf(f string, a ...any) { l.add("error", f, a...) }
func (l *logRec) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.got...)
}
func (l *logRec) count(level, sub string) int {
	n := 0
	for _, s := range l.lines() {
		if strings.HasPrefix(s, level+": ") && strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

// Issue #158: a paused relay reads nothing from the box and logs no error,
// one INFO line when the pause begins and one when it ends.
func TestYield_PausedRelayReadsNothingAndLogsNoError(t *testing.T) {
	w := newYieldWorld(t)
	rec := &logRec{}
	w.agent.log = rec
	w.agent.yield.log = rec

	w.box.HoldSession(ownerPhone)
	w.round() // the round that finds the owner on the box
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}
	w.hub.mu.Lock()
	calls := len(w.calls)
	w.hub.mu.Unlock()
	logins := w.box.Logins()

	for range 5 {
		w.round()
	}
	w.hub.mu.Lock()
	moreCalls := len(w.calls) - calls
	w.hub.mu.Unlock()
	if moreCalls != 0 || w.box.Logins() != logins {
		t.Fatalf("paused for 5 rounds: %d box reads, %d logins, want none", moreCalls, w.box.Logins()-logins)
	}
	if n := rec.count("error", ""); n != 0 {
		t.Fatalf("%d ERROR line(s) while paused: %v", n, rec.lines())
	}
	if n := rec.count("info", "yields and pauses"); n != 1 {
		t.Fatalf("%d « pause begins » line(s), want 1: %v", n, rec.lines())
	}

	// The owner leaves; once the backoff has run out the relay looks, finds
	// the box free and its snapshots resume.
	w.box.DropSession()
	w.clock.set(w.clock.now().Add(2 * time.Minute))
	w.round()
	w.hub.mu.Lock()
	resumed := 0
	for _, c := range w.calls[calls:] {
		if c == "GET /api/devices" {
			resumed++
		}
	}
	w.hub.mu.Unlock()
	if resumed == 0 {
		t.Fatal("the snapshots did not resume once the pause was over")
	}
	if n := rec.count("info", "free again"); n != 1 {
		t.Fatalf("%d « pause over » line(s), want 1: %v", n, rec.lines())
	}
	if n := rec.count("error", ""); n != 0 {
		t.Fatalf("%d ERROR line(s): %v", n, rec.lines())
	}
}
