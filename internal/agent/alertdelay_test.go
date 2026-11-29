package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/ztef6600p"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/snapshot"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Issue #140: a new device must reach the household in under a minute. On
// the relay's side that means the observations snapshot that carries it
// leaves for the hub within RelayReportBudget of the device joining the box,
// whatever the long poll is doing. Against the F6600P mock, on a clock that
// moves only as the relay's own work would make it move: the hub holds each
// long poll for exactly the wait the relay asked for, and a box read costs
// what it costs on the real box.

// Measured on the household's F6600P (PC relay log, 2026-11-28): the device
// list answers in about 1.5 s, the observations in 2.6 to 3.1 s.
const (
	boxDevicesRead = 1500 * time.Millisecond
	boxObserveRead = 3 * time.Second
)

const delayNewcomer = "aa:11:22:33:44:55"

// delayHub is the /relay/v1 surface, holding each long poll for the wait the
// relay asked for, and keeping every observations snapshot it was sent.
type delayHub struct {
	mu     sync.Mutex
	clock  *arClock
	bundle trust.Signed[trust.Bundle]
	waits  []time.Duration
	posted []postedObservations
}

type postedObservations struct {
	asOf, received time.Time
	macs           map[string]bool
}

func (h *delayHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "POST /relay/v1/heartbeat":
		_ = json.NewEncoder(w).Encode(heartbeatResponse{Lease: leaseActive, Epoch: 1, TTLSeconds: 60, BundleVersion: 1})
	case "GET /relay/v1/trust":
		_ = json.NewEncoder(w).Encode(h.bundle)
	case "GET /relay/v1/commands":
		wait, err := time.ParseDuration(r.URL.Query().Get("wait"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		h.mu.Lock()
		h.waits = append(h.waits, wait)
		h.mu.Unlock()
		// Nothing to do: the hub answers when the wait runs out.
		h.clock.set(h.clock.now().Add(wait))
		w.WriteHeader(http.StatusNoContent)
	case "POST /relay/v1/snapshots":
		var signed trust.SignedSnapshot
		if err := json.NewDecoder(r.Body).Decode(&signed); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		snap, err := signed.Unverified()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if snap.Kind == snapshot.KindObservations {
			var body snapshot.Observations
			if err := json.Unmarshal(snap.Body, &body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			macs := map[string]bool{}
			for _, o := range body.Hosts {
				if o.Associated {
					macs[strings.ToLower(o.MAC)] = true
				}
			}
			h.mu.Lock()
			h.posted = append(h.posted, postedObservations{asOf: snap.AsOf, received: h.clock.now(), macs: macs})
			h.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (h *delayHub) observations() []postedObservations {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]postedObservations(nil), h.posted...)
}

func (h *delayHub) lastWait() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.waits[len(h.waits)-1]
}

// observeAPI stands in for the in-memory API, reduced to the two reads the
// relay reports: like it, each call builds the adapter afresh and logs in,
// and each read moves the clock by what it takes on the real box.
//
// afterRead, when set, runs once an observations read has been answered and
// paid for: a device that joins then is the worst case, it just missed one.
func observeAPI(boxURL string, y *Yield, clock *arClock, afterRead *func()) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var cost time.Duration
		switch r.URL.Path {
		case "/api/devices":
			cost = boxDevicesRead
		case "/api/observations":
			cost = boxObserveRead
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
			if r.URL.Path == "/api/devices" {
				out, err = gw.Devices(r.Context())
			} else {
				var obs []domain.Observation
				if obs, err = gw.Observe(r.Context()); err == nil {
					out = port.NewObservationViews(obs, nil)
				}
			}
		}
		switch {
		case errors.Is(err, domain.ErrSessionHeld):
			http.Error(rw, err.Error(), http.StatusServiceUnavailable)
		case err != nil:
			http.Error(rw, err.Error(), http.StatusBadGateway)
		default:
			clock.set(clock.now().Add(cost))
			_ = json.NewEncoder(rw).Encode(out)
			if r.URL.Path == "/api/observations" && *afterRead != nil {
				(*afterRead)()
				*afterRead = nil
			}
		}
	})
}

type delayWorld struct {
	t     *testing.T
	box   *mockrouter.F6600P
	clock *arClock
	hub   *delayHub
	agent *Agent
	// afterRead runs once, right after the next observations read.
	afterRead func()
}

// newDelayWorld runs a relay on the production timings.
func newDelayWorld(t *testing.T) *delayWorld {
	t.Helper()
	owner, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	relay, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	w := &delayWorld{t: t, box: mockrouter.NewF6600P("admin", "admin"), clock: &arClock{t: arT0}}
	w.box.EnableParking()
	boxSrv := httptest.NewServer(w.box.Handler())
	t.Cleanup(boxSrv.Close)

	s, err := trust.Sign(owner, trust.DomainBundle, trust.Bundle{
		TenantID: arTenant, Version: 1, IssuedAt: arT0, Owner: owner.Public(),
		Relays: []trust.Relay{{AgentID: arAgent, Kind: "pc", Keys: relay.Public()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	w.hub = &delayHub{clock: w.clock, bundle: s}
	hubSrv := httptest.NewServer(w.hub)
	t.Cleanup(hubSrv.Close)

	y := NewYield()
	ag, err := New(Config{
		HubURL: hubSrv.URL, Handler: observeAPI(boxSrv.URL, y, w.clock, &w.afterRead), Yield: y,
		State: &MemoryState{Data: StateData{
			HubURL: hubSrv.URL, AgentID: arAgent, TenantID: arTenant, Token: "kga_test",
			Identity: relay.Marshal(), OwnerKey: owner.Public().SigningKey(),
		}},
		LANIP: yieldLANIP,
		Clock: w.clock.now,
		// The production values: the point is what a household gets.
		Timings: DefaultTimings(),
	})
	if err != nil {
		t.Fatal(err)
	}
	w.agent = ag
	return w
}

// runFor runs the relay's loop until the clock has moved by d.
func (w *delayWorld) runFor(d time.Duration) {
	end := w.clock.now().Add(d)
	for w.clock.now().Before(end) {
		before := w.clock.now()
		w.agent.tick(context.Background())
		if !w.clock.now().After(before) {
			w.t.Fatal("a round of the relay took no time: it would spin")
		}
	}
}

func TestAlertDelay_RelayReportsANewDeviceWithinItsBudget(t *testing.T) {
	budget := RelayReportBudget(DefaultTimings())
	if budget > 30*time.Second {
		t.Fatalf("the relay's report budget is %s: with the hub's window and sweep, an alert would take more than a minute", budget)
	}
	newcomer := mockrouter.Station{MAC: delayNewcomer, Hostname: "TECNO-POP-10", IP: "192.168.1.77"}
	for name, join := range map[string]func(w *delayWorld) time.Time{
		// Between two rounds, while the relay waits on its long poll.
		"during the long poll": func(w *delayWorld) time.Time {
			w.runFor(7 * time.Second)
			w.box.Join(newcomer)
			return w.clock.now()
		},
		// The worst case: just after a read, which therefore missed it.
		"just after a read": func(w *delayWorld) time.Time {
			var at time.Time
			w.afterRead = func() { w.box.Join(newcomer); at = w.clock.now() }
			w.runFor(30 * time.Second)
			if at.IsZero() {
				t.Fatal("no observations read in 30 s")
			}
			return at
		},
	} {
		w := newDelayWorld(t)
		w.runFor(time.Minute) // the lease, the baseline, a steady cadence
		joined := join(w)
		w.runFor(time.Minute)

		var first *postedObservations
		for _, p := range w.hub.observations() {
			if p.asOf.After(joined) && p.macs[delayNewcomer] {
				first = &p
				break
			}
		}
		if first == nil {
			t.Fatalf("%s: no observations snapshot carried the new device within a minute", name)
		}
		took := first.received.Sub(joined)
		t.Logf("joined %s: on its way to the hub after %s (budget %s)", name, took, budget)
		if took > budget {
			t.Errorf("joined %s: the new device reached the hub %s after joining the box, want at most %s", name, took, budget)
		}
	}
}

func TestAlertDelay_TheLongPollComesBackForTheNextObservations(t *testing.T) {
	w := newDelayWorld(t)
	w.runFor(time.Minute)
	obs := w.hub.observations()
	if len(obs) < 3 {
		t.Fatalf("%d observations snapshots in a minute", len(obs))
	}
	every := DefaultTimings().ObservationsEvery
	for i := 1; i < len(obs); i++ {
		// The read starts on time; the gap between two snapshots is the
		// cadence plus what one round of box work costs.
		if gap := obs[i].asOf.Sub(obs[i-1].asOf); gap > every+boxDevicesRead+boxObserveRead {
			t.Errorf("observations %d and %d are %s apart, want about %s", i-1, i, gap, every)
		}
	}
}

func TestAlertDelay_APausedRelayDoesNotSpinOnTheLongPoll(t *testing.T) {
	w := newDelayWorld(t)
	w.runFor(30 * time.Second)

	// The owner comes home: the relay yields and reads nothing, so no
	// snapshot is due. Its long poll goes back to the full wait instead of
	// coming back at once for a snapshot it will not take.
	w.box.HoldSession(ownerPhone)
	w.runFor(time.Minute)
	if st := w.agent.Status(); st.State != StatusPaused {
		t.Fatalf("status = %+v, want paused", st)
	}
	if got := w.hub.lastWait(); got != DefaultTimings().LongPoll {
		t.Fatalf("the paused relay long-polls for %s, want the full %s", got, DefaultTimings().LongPoll)
	}
}
