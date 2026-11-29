package app

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/inventory"
	inventoryusecase "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/inventory/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/snapshot"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Issue #140: a device that joins the box reaches the household in under a
// minute. The relay's share is RelayReportBudget (internal/agent's
// alert-delay test, against the F6600P mock); this is the hub's share, on
// the production window: from the snapshot that carries the newcomer to the
// push handed to Expo. The hub's clock is moved by hand, so the two minutes
// the household used to wait are not waited here either.

// pushSlack is what is left for Expo, FCM and the phone once the push is
// handed over: Expo answers a send in well under a second, and a
// high-priority FCM message wakes a phone in Doze.
const pushSlack = 10 * time.Second

// syncClock is a clock the test moves by hand while the hub's sweeps read
// it from their own goroutines.
type syncClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *syncClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *syncClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func TestAlertDelay_HubPushesANewDeviceWithinTheMinute(t *testing.T) {
	// The budget first: what the code promises, before what it does.
	hubBudget := inventoryusecase.AlertWindow + inventory.SweepInterval + outboxPollInterval
	if total := agent.RelayReportBudget(agent.DefaultTimings()) + hubBudget + pushSlack; total >= time.Minute {
		t.Fatalf("relay %s + hub %s + push %s = %s: a new device would reach the household after a minute",
			agent.RelayReportBudget(agent.DefaultTimings()), hubBudget, pushSlack, total)
	}

	clock := &syncClock{now: time.Now()}
	srv, app := newRunningTestHub(t, WithClock(clock.Now)) // the production window
	pusher := consolePusher(t, app)
	h := signupHousehold(t, srv)
	r := h.activeRelay(t)
	if code, b := h.owner.do("PUT", h.path("push-tokens"), map[string]any{"token": testPushToken, "platform": "android"}); code != http.StatusNoContent {
		t.Fatalf("PUT push-tokens = %d %v", code, b)
	}
	salon := station("ac:bb:cc:00:00:11", "Phone-Salon", "192.168.1.10")
	if code, _ := r.pushObservations(snapshot.Observations{Hosts: []port.ObservationView{salon}}); code != http.StatusNoContent {
		t.Fatal("the baseline snapshot was refused")
	}

	arrived := clock.Now()
	newcomer := stationAt("aa:11:22:33:44:55", "TECNO-POP-10", "192.168.1.77", arrived)
	if code, _ := r.pushObservations(snapshot.Observations{Hosts: []port.ObservationView{salon, newcomer}}); code != http.StatusNoContent {
		t.Fatal("the snapshot with the newcomer was refused")
	}

	// The window still groups arrivals until it is up: nothing goes out
	// before, whatever the sweep does meanwhile.
	clock.advance(inventoryusecase.AlertWindow - time.Second)
	time.Sleep(inventory.SweepInterval + outboxPollInterval + 500*time.Millisecond)
	if n := len(pusher.Pushed()); n != 0 {
		t.Fatalf("%d push(es) before the window was up", n)
	}

	// The window is up: the next sweep announces it, the outbox hands it to
	// the alerts, and the push goes out.
	clock.advance(time.Second)
	waited := time.Now()
	got := waitForPush(t, pusher, testPushToken, inventory.SweepInterval+outboxPollInterval+5*time.Second)
	onTheWire := time.Since(waited) // the sweep and the outbox run on real time
	if got.Msg.Data["mac"] != "aa:11:22:33:44:55" {
		t.Fatalf("pushed %v, want the newcomer", got.Msg.Data)
	}

	var sentAt time.Time
	if err := testPool(t).QueryRow(context.Background(),
		`SELECT sent_at FROM hub_alert_deliveries WHERE tenant_id = $1 AND channel = 'push'`, h.tenantID).Scan(&sentAt); err != nil {
		t.Fatal(err)
	}
	hubDelay := sentAt.Sub(arrived) + onTheWire
	total := agent.RelayReportBudget(agent.DefaultTimings()) + hubDelay
	t.Logf("snapshot → push: %s on the hub's clock + %s for the sweep and the outbox; with the relay's %s: %s",
		sentAt.Sub(arrived).Round(time.Millisecond), onTheWire.Round(time.Millisecond),
		agent.RelayReportBudget(agent.DefaultTimings()), total.Round(time.Millisecond))
	if hubDelay > hubBudget+time.Second {
		t.Errorf("the hub took %s from the snapshot to the push, want at most %s", hubDelay, hubBudget)
	}
	if total+pushSlack >= time.Minute {
		t.Errorf("box → push took up to %s, plus %s for the phone: over a minute", total, pushSlack)
	}
}
