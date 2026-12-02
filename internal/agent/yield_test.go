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

// Issue #168: a command the owner signed that reaches the relay through the
// hub, a read included, means the owner is not on the LAN: their phone at
// home talks to the box directly and never through the relay. The session
// they left open on the box sits there ~5 min 30 before the box drops it;
// the relay takes the box back at once instead of serving old data all that
// time.
func TestYield_OwnerReadThroughTheHubTakesTheBoxBackAtOnce(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}

	// The owner left home: their session is still open on the box. The
	// fake clock does not move: nothing waits for a backoff or a look.
	preempts := w.box.Preempts()
	started := time.Now()
	res := w.sendSigned(w.owner, "GET", "/api/devices")
	if took := time.Since(started); took >= 5*time.Second {
		t.Fatalf("the owner's read took %s, want under 5 s", took)
	}
	if res.Status != http.StatusOK || res.ServedFrom != "" || !res.AsOf.IsZero() {
		t.Fatalf("owner read through the hub = %d served_from %q as_of %s, want 200 fresh from the box",
			res.Status, res.ServedFrom, res.AsOf)
	}
	var devices []map[string]any
	if err := json.Unmarshal(res.Body, &devices); err != nil || len(devices) == 0 {
		t.Fatalf("body = %s (%v), want the device list", res.Body, err)
	}
	if w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("box held by %q after %d preempts, want the relay back on it",
			w.box.Holder(), w.box.Preempts()-preempts)
	}
	if paused, _ := w.agent.yield.Paused(); paused {
		t.Fatal("the relay took the box back and still says paused")
	}
	w.round()
	if st := w.agent.Status(); st.State != StatusActive || w.lastPaused() {
		t.Fatalf("status after the owner's read = %+v (heartbeat paused %v), want active", st, w.lastPaused())
	}
}

// The relay has not noticed the owner's session yet: the owner's read
// through the hub takes the box all the same, and is answered fresh.
func TestYield_OwnerReadTakesTheBoxBeforeTheRelayNoticedTheOwner(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	preempts := w.box.Preempts()

	res := w.sendSigned(w.owner, "GET", "/api/devices")
	if res.Status != http.StatusOK || res.ServedFrom != "" {
		t.Fatalf("owner read = %d %q %s, want 200 from the box", res.Status, res.ServedFrom, res.Body)
	}
	if w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("box held by %q after %d preempts, want the relay", w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// ownerStaysHome plays the ping-pong #144 was about: the app reaches the
// relay by mistake (a missed « at home » probe) while the phone is at home.
// Its read takes the box back; the phone takes it again on its next local
// read, and the relay's next round meets it. It returns when the read took
// the box: the last device list the relay read.
func (w *yieldWorld) ownerStaysHome() time.Time {
	w.t.Helper()
	w.box.HoldSession(ownerPhone)
	w.round()
	readAt := w.clock.now()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.Status != http.StatusOK || res.ServedFrom != "" {
		w.t.Fatalf("owner read = %d %q, want the box taken back", res.Status, res.ServedFrom)
	}
	w.box.HoldSession(ownerPhone) // the phone at home reads the box again
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		w.t.Fatalf("status = %+v once the phone took the box again, want paused", st)
	}
	return readAt
}

// The owner's phone takes the box again right after a read took it back:
// it is at home, whatever path the read took. From then on the relay does
// as #144 says: reads from its last read, dated, the owner's session left
// alone, until the box is free again.
func TestYield_APhoneStillAtHomeStopsReadsTakingTheBoxBack(t *testing.T) {
	w := newYieldWorld(t)
	readAt := w.ownerStaysHome()

	preempts, logins := w.box.Preempts(), w.box.Logins()
	for range 3 {
		res := w.sendSigned(w.owner, "GET", "/api/devices")
		if res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot || !res.AsOf.Equal(readAt) {
			t.Fatalf("owner read with the phone at home = %d served_from %q as_of %s, want 200 from the last read as of %s",
				res.Status, res.ServedFrom, res.AsOf, readAt)
		}
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts || w.box.Logins() != logins {
		t.Fatalf("the owner's reads touched the box: holder %q, %d preempts, %d logins",
			w.box.Holder(), w.box.Preempts()-preempts, w.box.Logins()-logins)
	}

	// The owner leaves later: the box drops their session, the relay's look
	// finds it free and the rule is the hub's again.
	w.box.DropSession()
	w.clock.set(w.clock.now().Add(time.Minute))
	w.round()
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status = %+v once the box is free, want active", st)
	}
	w.clock.set(w.clock.now().Add(DefaultHomeProof))
	w.box.HoldSession(ownerPhone) // home again, then away with the session open
	w.round()
	preempts = w.box.Preempts()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.ServedFrom != "" || w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("after the box was free once, owner read served_from %q, holder %q: want the box taken back",
			res.ServedFrom, w.box.Holder())
	}
}

// Field test 2026-12-02: the phone's ping-pong at home said « at home », then
// the phone left with its session still open on the box (the F6600P keeps
// it ~5 min). The verdict holds DefaultHomeHold, not for good: within it the
// owner's reads come from the last read; past it, the owner's read through
// the hub takes the box back from that old session and is fresh; and the
// phone really at home takes the box again, which re-arms the hold.
func TestYield_TheOwnerAtHomeVerdictHoldsAMinuteNotForGood(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()
	homeAt := w.clock.now()
	if w.agent.yield.readTakesBack() {
		t.Fatal("after the ping-pong the owner's reads still take the box back")
	}

	// Within the hold: the last read, the owner's session left alone.
	w.clock.set(homeAt.Add(20 * time.Second))
	preempts := w.box.Preempts()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot {
		t.Fatalf("owner read within the hold = %d served_from %q, want 200 from the last read", res.Status, res.ServedFrom)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("a read within the hold touched the owner's session: holder %q, %d preempts",
			w.box.Holder(), w.box.Preempts()-preempts)
	}

	// The phone has left; the box still names its session. Once the hold
	// has run out the owner's read takes the box back and is fresh.
	// The relay's round there keeps its lease; its probe meets the old
	// session and pauses again, which is no new ping-pong.
	w.clock.set(homeAt.Add(DefaultHomeHold - 2*time.Second))
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused || w.box.Holder() != ownerPhone {
		t.Fatalf("status = %+v, holder %q: want the relay paused on the owner's old session", st, w.box.Holder())
	}
	tookAt := w.clock.now()
	res := w.sendSigned(w.owner, "GET", "/api/devices")
	if res.Status != http.StatusOK || res.ServedFrom != "" || !res.AsOf.IsZero() {
		t.Fatalf("owner read after the hold = %d served_from %q as_of %s, want 200 fresh from the box",
			res.Status, res.ServedFrom, res.AsOf)
	}
	if w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("after the hold box held by %q after %d preempts, want the relay back on it",
			w.box.Holder(), w.box.Preempts()-preempts)
	}

	// A phone really at home takes the box again: a second ping-pong, the
	// hold is armed again and the reads leave its session alone.
	w.box.HoldSession(ownerPhone)
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v once the phone took the box again, want paused", st)
	}
	preempts = w.box.Preempts()
	res = w.sendSigned(w.owner, "GET", "/api/devices")
	if res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot || !res.AsOf.Equal(tookAt) {
		t.Fatalf("owner read after the second ping-pong = %d served_from %q as_of %s, want the last read as of %s",
			res.Status, res.ServedFrom, res.AsOf, tookAt)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("a read after the second ping-pong touched the owner's session: holder %q, %d preempts",
			w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// A ping-pong arms the verdict once: the relay's own later probes that meet
// the session the owner left open, long after, are no new ping-pong, and do
// not keep the owner's reads off the box past the hold.
func TestYield_OnlyANewTakeBackArmsTheOwnerAtHomeVerdictAgain(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()
	homeAt := w.clock.now()

	// The phone left, its session stays; the relay's probe after each
	// backoff (a minute here) meets it and pauses again.
	for range 3 {
		w.clock.set(w.clock.now().Add(time.Minute))
		w.agent.tick(context.Background())
		if st := w.agent.Status(); st.State != StatusPaused || w.box.Holder() != ownerPhone {
			t.Fatalf("status = %+v, holder %q: want the relay paused on the owner's session", st, w.box.Holder())
		}
	}
	if w.clock.now().Sub(homeAt) < DefaultHomeHold {
		t.Fatal("the test did not get past the hold")
	}
	if !w.agent.yield.readTakesBack() {
		t.Fatal("the relay's own probes kept the owner-at-home verdict past the hold")
	}
	preempts := w.box.Preempts()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.Status != http.StatusOK || res.ServedFrom != "" {
		t.Fatalf("owner read = %d served_from %q, want 200 fresh from the box", res.Status, res.ServedFrom)
	}
	if w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("box held by %q after %d preempts, want the relay", w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// A read the relay never made has no last read: with the phone at home it
// looks once (a login that evicts nobody) and says the owner is at home.
func TestYield_OwnerReadWithoutALastReadSaysTheOwnerIsHome(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()

	preempts := w.box.Preempts()
	// The filter: no round of the relay's reads it (#151).
	status, body := w.send(w.owner, "GET", "/api/filter")
	if status != http.StatusServiceUnavailable || !strings.Contains(body, "owner_at_home") {
		t.Fatalf("owner read with no last read = %d %s, want 503 owner_at_home", status, body)
	}
	if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
		t.Fatalf("box held by %q after %d preempts", w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// A write must apply: the owner's write takes the box back at once,
// whatever holds it (#94, kept by #144), the phone at home included.
func TestYield_OwnerWriteTakesTheBoxBack(t *testing.T) {
	const mac = "aa:bb:cc:00:44:01"
	w := newYieldWorld(t)
	w.ownerStaysHome()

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

// The phone was at home, then the owner really left: their session is gone
// from the box. An owner read makes the relay look again well before the
// backoff (half a minute at most), finds the box free and answers fresh.
func TestYield_OwnerReadOnceTheOwnerIsGoneIsFresh(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()
	w.box.DropSession()

	// Within the half minute, still the last read: no login per read.
	logins := w.box.Logins()
	if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.ServedFrom != trust.ServedFromSnapshot {
		t.Fatalf("read right after the pause served_from %q, want the last read", res.ServedFrom)
	}
	if w.box.Logins() != logins {
		t.Fatal("the paused relay logged in for a read it could answer from the last read")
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

// The phone still at home: a look at most every half minute, one login that
// evicts nobody, and the last read again.
func TestYield_OwnerReadsLookAtTheBoxAtMostEveryHalfMinute(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()

	preempts := w.box.Preempts()
	w.clock.set(w.clock.now().Add(DefaultOwnerLook))
	logins := w.box.Logins()
	for range 3 {
		if res := w.sendSigned(w.owner, "GET", "/api/devices"); res.Status != http.StatusOK || res.ServedFrom != trust.ServedFromSnapshot {
			t.Fatalf("owner read = %d served_from %q, want the last read", res.Status, res.ServedFrom)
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

// Issue #168, #144 unchanged: at home, the relay's own rounds never take the
// box from the owner, however long they stay and however many backoffs run
// out. Only a command from the hub does.
func TestYield_TheRelaysOwnRoundsNeverTakeTheBoxAtHome(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	preempts := w.box.Preempts()
	for range 40 { // 10 minutes, ten backoffs
		w.clock.set(w.clock.now().Add(15 * time.Second))
		w.agent.tick(context.Background())
		if st := w.agent.Status(); st.State != StatusPaused {
			t.Fatalf("status = %+v with the owner at home, want paused", st)
		}
		if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
			t.Fatalf("box held by %q after %d preempts: a round took the box from the owner",
				w.box.Holder(), w.box.Preempts()-preempts)
		}
	}
}

// Issue #168 (#158): while paused the relay reads neither the devices nor
// the reserved Wi-Fi; once each backoff runs out it asks the box one thing
// only, is it free?, and the owner still there renews the pause.
func TestYield_APausedRelayOnlyProbesTheBox(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}

	before, logins := w.callCount(), w.box.Logins()
	for range 30 { // 5 minutes: five backoffs of a minute
		w.clock.set(w.clock.now().Add(10 * time.Second))
		w.agent.tick(context.Background())
	}
	calls := w.callsSince(before)
	for _, c := range calls {
		if c != "GET "+probeRoute {
			t.Fatalf("the paused relay asked the box %q (all: %v), want only the probe %s", c, calls, probeRoute)
		}
	}
	if len(calls) < 4 || len(calls) > 5 || w.box.Logins()-logins != len(calls) {
		t.Fatalf("5 minutes paused: %d probe(s), %d login(s), want one per backoff (4 or 5)", len(calls), w.box.Logins()-logins)
	}
	if w.box.Holder() != ownerPhone {
		t.Fatalf("box held by %q, want the owner", w.box.Holder())
	}

	// The owner leaves: the next probe finds the box free, and the relay's
	// reads resume in the same round.
	w.box.DropSession()
	before = w.callCount()
	w.clock.set(w.clock.now().Add(time.Minute))
	w.agent.tick(context.Background())
	calls = w.callsSince(before)
	if len(calls) < 2 || calls[0] != "GET "+probeRoute || calls[1] != "GET /api/devices" {
		t.Fatalf("once the box is free the relay asked %v, want the probe then the device list", calls)
	}
	if st := w.agent.Status(); st.State != StatusActive {
		t.Fatalf("status = %+v once the box is free, want active", st)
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
