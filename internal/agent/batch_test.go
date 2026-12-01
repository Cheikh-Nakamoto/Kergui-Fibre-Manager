package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/catalog"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/ztef6600p"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Issue #152: through the relay a refresh sent one signed command per read,
// each taking the box and followed on its own by the phone. A lot of reads
// (GET /api/batch) is one command: the relay runs its reads one after the
// other on its single box session and signs one result holding each answer.
// It refuses a lot that would write or reach past its allow-list, takes the
// box back for the owner like a single read (#168), keeps the « last read »
// rule (#144) while the owner's phone is at home, and applies the
// member delegations (#47) as it does to a single read.

// sharedBoxAPI stands in for the in-memory API as it runs in the relay (the
// core and `kergui serve` both build it on router.NewSharedFactory): one
// long-lived session on the box, a login only when there is none.
func sharedBoxAPI(boxURL string, y *Yield) http.Handler {
	gw, gerr := router.NewSharedFactory(catalog.New()).New(ztef6600p.ID, boxURL, port.RouterOptions{Preempt: y.AllowPreempt})
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if gerr != nil {
			http.Error(rw, gerr.Error(), http.StatusInternalServerError)
			return
		}
		var out any
		err := gw.Login(r.Context(), domain.Credentials{Username: "admin", Password: "admin"})
		if err == nil {
			switch r.Method + " " + r.URL.Path {
			case "GET /api/devices":
				out, err = gw.Devices(r.Context())
			case "GET /api/wifi/blocked":
				var macs []domain.MAC
				macs, err = gw.(port.WiFiAccessControl).WiFiBlockedMACs(r.Context())
				list := []string{}
				for _, m := range macs {
					list = append(list, m.String())
				}
				out = list
			case "GET /api/filter":
				out = map[string]bool{"enabled": true}
			default:
				http.Error(rw, "not implemented", http.StatusNotImplemented)
				return
			}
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

// lot is the body of a lot reading paths.
func lot(t *testing.T, paths ...string) []byte {
	t.Helper()
	body, err := trust.BatchBody(paths)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// runLot has the hub hand ag a lot who signed at at, and opens the result
// the relay signed, as the phone's core does.
func runLot(t *testing.T, ag *Agent, who *trust.Identity, at time.Time, method string, body []byte) trust.Result {
	t.Helper()
	sc, err := trust.NewCommand(who, arTenant, method, trust.PathBatch, body, at, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	q := &queuedCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc, Body: body}
	signed, err := ag.signResult(q, ag.execute(context.Background(), q))
	if err != nil {
		t.Fatal(err)
	}
	res, err := ag.verifier.VerifyResult(signed, cmd.CmdID)
	if err != nil {
		t.Fatalf("the relay's result does not verify: %v", err)
	}
	return res
}

func (w *yieldWorld) callsSince(n int) []string {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return append([]string(nil), w.calls[n:]...)
}

func (w *yieldWorld) callCount() int {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return len(w.calls)
}

func readPaths(res trust.Result) []string {
	var out []string
	for _, r := range res.Reads {
		out = append(out, r.Path)
	}
	return out
}

func TestBatch_RunsEveryReadInOneCommandOnOneSession(t *testing.T) {
	w := newYieldWorldOn(t, sharedBoxAPI)
	logins, before := w.box.Logins(), w.callCount()

	reads := []string{"/api/devices", "/api/wifi/blocked", "/api/filter"}
	res := runLot(t, w.agent, w.owner, w.clock.now(), http.MethodGet, lot(t, reads...))
	if res.Status != http.StatusOK || !slices.Equal(readPaths(res), reads) {
		t.Fatalf("lot = %d reads %v, want 200 and each read in order", res.Status, readPaths(res))
	}
	for _, r := range res.Reads {
		if r.Status != http.StatusOK || r.ServedFrom != "" {
			t.Fatalf("read %s = %d served_from %q %s, want 200 from the box", r.Path, r.Status, r.ServedFrom, r.Body)
		}
	}
	var devices []map[string]any
	if err := json.Unmarshal(res.Reads[0].Body, &devices); err != nil || len(devices) == 0 {
		t.Fatalf("devices = %s (%v), want the box's list", res.Reads[0].Body, err)
	}
	want := []string{"GET /api/devices", "GET /api/wifi/blocked", "GET /api/filter"}
	if got := w.callsSince(before); !slices.Equal(got, want) {
		t.Fatalf("the box was asked %v, want each read once, in order", got)
	}
	if n := w.box.Logins() - logins; n != 0 {
		t.Fatalf("the lot logged in %d times: it must run on the relay's session", n)
	}
}

func TestBatch_RefusesAWriteOrARouteOffTheList(t *testing.T) {
	w := newYieldWorld(t)
	before := w.callCount()
	for name, tc := range map[string]struct {
		method string
		body   string
	}{
		"a lot signed as a write": {http.MethodPost, `{"reads":[{"method":"GET","path":"/api/devices"}]}`},
		"a write inside":          {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/devices"},{"method":"POST","path":"/api/devices/aa:bb:cc:00:44:01/block"}]}`},
		"the login":               {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/devices"},{"method":"GET","path":"/api/login"}]}`},
		"a read not on the list":  {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/labels"}]}`},
		"a write's path, as GET":  {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/internet/cut"}]}`},
		"a lot inside a lot":      {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/batch"}]}`},
		"a query":                 {http.MethodGet, `{"reads":[{"method":"GET","path":"/api/usage?period=2026-01"}]}`},
	} {
		res := runLot(t, w.agent, w.owner, w.clock.now(), tc.method, []byte(tc.body))
		if res.Status != http.StatusForbidden || len(res.Reads) != 0 {
			t.Errorf("%s = %d with %d reads %s, want 403 and no read", name, res.Status, len(res.Reads), res.Body)
		}
	}
	if got := w.callsSince(before); len(got) != 0 {
		t.Fatalf("a refused lot reached the box: %v", got)
	}
}

// TestBatch_OwnerLotWhileYieldedFollowsTheLastReadRule (#144): the owner at
// home keeps the box. Each read of the owner's lot is answered from the
// relay's last read, dated; the lot looks at the box at most once, and never
// takes it back.
// Issue #168: the owner's lot through the hub takes the box back like a
// single read, at once, and every read of it is fresh from the box.
func TestBatch_OwnerLotThroughTheHubTakesTheBoxBack(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()
	if paused, _ := w.agent.yield.Paused(); !paused {
		t.Fatal("the relay did not pause for the owner")
	}
	preempts := w.box.Preempts()
	reads := []string{"/api/devices", "/api/wifi/blocked", "/api/filter"}
	res := runLot(t, w.agent, w.owner, w.clock.now(), http.MethodGet, lot(t, reads...))
	if res.Status != http.StatusOK || !slices.Equal(readPaths(res), reads) {
		t.Fatalf("lot = %d %v", res.Status, readPaths(res))
	}
	for _, r := range res.Reads {
		if r.Status != http.StatusOK || r.ServedFrom != "" || !r.AsOf.IsZero() {
			t.Fatalf("%s = %d served_from %q as_of %s, want 200 fresh from the box", r.Path, r.Status, r.ServedFrom, r.AsOf)
		}
	}
	if w.box.Holder() != yieldLANIP+"(user)" || w.box.Preempts() == preempts {
		t.Fatalf("box held by %q after %d preempts, want the relay back on it", w.box.Holder(), w.box.Preempts()-preempts)
	}
}

// With the owner's phone at home (it took the box again right after a read
// through the hub took it), a lot follows #144's « last read » rule.
func TestBatch_OwnerLotWithThePhoneAtHomeFollowsTheLastReadRule(t *testing.T) {
	w := newYieldWorld(t)
	w.ownerStaysHome()
	if paused, _ := w.agent.yield.Paused(); !paused {
		t.Fatal("the relay did not pause for the owner")
	}
	preempts := w.box.Preempts()
	reads := []string{"/api/devices", "/api/wifi/blocked", "/api/filter"}

	check := func(when string, res trust.Result, before int) {
		t.Helper()
		if res.Status != http.StatusOK || !slices.Equal(readPaths(res), reads) {
			t.Fatalf("%s: lot = %d %v", when, res.Status, readPaths(res))
		}
		for _, r := range res.Reads[:2] {
			if r.Status != http.StatusOK || r.ServedFrom != trust.ServedFromSnapshot || r.AsOf.IsZero() {
				t.Fatalf("%s: %s = %d served_from %q as_of %s, want 200 from the last read",
					when, r.Path, r.Status, r.ServedFrom, r.AsOf)
			}
		}
		// The filter: no read of it to answer from, the owner on the box.
		if r := res.Reads[2]; r.Status != http.StatusServiceUnavailable || !strings.Contains(string(r.Body), "owner_at_home") {
			t.Fatalf("%s: filter = %d %s, want 503 owner_at_home", when, r.Status, r.Body)
		}
		if got := w.callsSince(before); len(got) > 1 {
			t.Fatalf("%s: the lot looked at the box %d times (%v), want once at most", when, len(got), got)
		}
		if w.box.Holder() != ownerPhone || w.box.Preempts() != preempts {
			t.Fatalf("%s: box held by %q after %d preempts: the owner's lot took the box", when, w.box.Holder(), w.box.Preempts()-preempts)
		}
	}

	before := w.callCount()
	check("paused", runLot(t, w.agent, w.owner, w.clock.now(), http.MethodGet, lot(t, reads...)), before)

	// Once DefaultOwnerLook has run, the lot looks at the box, once, finds
	// the owner still there, and answers the rest from the last reads.
	w.clock.set(w.clock.now().Add(DefaultOwnerLook + time.Second))
	before = w.callCount()
	check("look due", runLot(t, w.agent, w.owner, w.clock.now(), http.MethodGet, lot(t, reads...)), before)
	if got := w.callsSince(before); len(got) != 1 {
		t.Fatalf("with the look due the lot asked the box %v, want one look", got)
	}
	if paused, _ := w.agent.yield.Paused(); !paused {
		t.Fatal("the relay found the owner on the box and did not stay paused")
	}
}

func TestBatch_MemberLotWaitsWhileTheOwnerIsHome(t *testing.T) {
	w := newYieldWorld(t)
	w.box.HoldSession(ownerPhone)
	w.round()
	before := w.callCount()
	res := runLot(t, w.agent, w.member, w.clock.now(), http.MethodGet, lot(t, "/api/devices", "/api/wifi/blocked"))
	if res.Status != http.StatusServiceUnavailable || !strings.Contains(string(res.Body), "owner_at_home") || len(res.Reads) != 0 {
		t.Fatalf("a member's lot with the owner home = %d %s, want 503 owner_at_home", res.Status, res.Body)
	}
	if got := w.callsSince(before); len(got) != 0 {
		t.Fatalf("a member's lot reached the box while the owner is home: %v", got)
	}
}

// TestBatch_DelegationRulesApplyToEachRead (#47): a lot is a read, so the
// rules are a read's, for every read in it.
func TestBatch_DelegationRulesApplyToEachRead(t *testing.T) {
	reads := []string{"/api/devices", "/api/usage"}
	ran := func(w *memberWorld, n int) []string { return w.ran[n:] }

	t.Run("control", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeControl)
		n := len(w.ran)
		res := runLot(t, w.agent, w.member, w.clock.now(), http.MethodGet, lot(t, reads...))
		if res.Status != http.StatusOK || !slices.Equal(readPaths(res), reads) {
			t.Fatalf("a control member's lot = %d %v %s", res.Status, readPaths(res), res.Body)
		}
		// The consumption is sampled first, as for a single read.
		want := []string{"GET /api/devices", "POST /api/usage/sample", "GET /api/usage"}
		if got := ran(w, n); !slices.Equal(got, want) {
			t.Fatalf("the box ran %v, want %v", got, want)
		}
	})

	t.Run("view", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeView)
		res := runLot(t, w.agent, w.member, w.clock.now(), http.MethodGet, lot(t, reads...))
		if res.Status != http.StatusOK || len(res.Reads) != 2 || res.Reads[0].Status != http.StatusOK {
			t.Fatalf("a view member's lot = %d %+v", res.Status, res.Reads)
		}
		n := len(w.ran)
		res = runLot(t, w.agent, w.member, w.clock.now(), http.MethodPost, lot(t, reads...))
		if res.Status != http.StatusForbidden || !strings.Contains(string(res.Body), "not delegated") || len(ran(w, n)) != 0 {
			t.Fatalf("a view member's lot signed as a write = %d %s, ran %v", res.Status, res.Body, ran(w, n))
		}
	})

	refused := func(t *testing.T, w *memberWorld, who *trust.Identity, want string) {
		t.Helper()
		n := len(w.ran)
		res := runLot(t, w.agent, who, w.clock.now(), http.MethodGet, lot(t, reads...))
		if res.Status != http.StatusForbidden || !strings.Contains(string(res.Body), want) || len(res.Reads) != 0 || len(ran(w, n)) != 0 {
			t.Fatalf("lot = %d %s with %d reads, ran %v; want 403 %q and nothing on the box", res.Status, res.Body, len(res.Reads), ran(w, n), want)
		}
	}
	t.Run("revoked", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeControl)
		w.change(func(b *trust.Bundle) { b.Revoke(w.member.KeyID()) })
		refused(t, w, w.member, "revoked")
	})
	t.Run("expired", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeView)
		w.clock.set(arT0.Add(trust.DelegationTTL))
		refused(t, w, w.member, "delegation has expired")
	})
	t.Run("owner only", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeControl)
		w.change(func(b *trust.Bundle) { b.OwnerOnly = true })
		refused(t, w, w.member, "owner-only")
	})
	t.Run("the hub's narrow key", func(t *testing.T) {
		w := newMemberWorld(t, trust.ScopeControl)
		hubKey, err := trust.Generate(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		w.change(func(b *trust.Bundle) {
			if err := b.DelegateHubKey(hubKey.Public(), "Kergui"); err != nil {
				t.Fatal(err)
			}
		})
		refused(t, w, hubKey, "hub_block may only block")
	})
}
