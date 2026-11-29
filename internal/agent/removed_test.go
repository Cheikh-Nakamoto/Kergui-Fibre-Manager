package agent

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// « Retirer ce relais » (#138): the owner signs a bundle without the relay
// and the hub revokes its token. Whichever the relay learns first, on its
// next contact it stops for good: no lease, no long poll, no box, and Run
// ends with ErrRemoved so `kergui serve` and the phone's service can say so.

func (w *memberWorld) polls() int {
	w.hub.mu.Lock()
	defer w.hub.mu.Unlock()
	return w.hub.polls
}

func TestRemoved_ABundleWithoutThisRelayStopsIt(t *testing.T) {
	w := newMemberWorld(t, trust.ScopeControl)
	if st := w.agent.Status().State; st != StatusActive {
		t.Fatalf("before: %s, want active", st)
	}
	polls := w.polls()

	w.bundle.Version++
	if _, err := w.bundle.RemoveRelay(arAgent); err != nil {
		t.Fatal(err)
	}
	w.publish()
	ran := len(w.ran)
	w.agent.tick(context.Background())

	if st := w.agent.Status().State; st != StatusRemoved {
		t.Fatalf("after the removal: %s, want %s", st, StatusRemoved)
	}
	if w.polls() != polls {
		t.Error("a removed relay still long-polled for commands")
	}
	if len(w.ran) != ran {
		t.Errorf("a removed relay still read the box: %v", w.ran[ran:])
	}
	// The removal survives a restart: the bundle that says so is kept.
	again, err := New(Config{HubURL: "http://127.0.0.1:1", Handler: http.NotFoundHandler(), State: w.state,
		Timings: Timings{Heartbeat: time.Millisecond, LongPoll: time.Millisecond, SnapshotEvery: time.Hour, HubTimeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := again.Run(ctx); !errors.Is(err, ErrRemoved) {
		t.Fatalf("Run after a restart = %v, want ErrRemoved", err)
	}
}

func TestRemoved_ACommandIsRefusedOnceRemoved(t *testing.T) {
	w := newMemberWorld(t, trust.ScopeControl)
	w.bundle.Version++
	if _, err := w.bundle.RemoveRelay(arAgent); err != nil {
		t.Fatal(err)
	}
	w.publish()
	w.agent.tick(context.Background())

	// Even the owner's own signed command: this relay is no longer the
	// household's, whatever the hub hands it.
	at := w.clock.now()
	sc, err := trust.NewCommand(w.owner, arTenant, http.MethodPost, "/api/devices/"+memberTarget+"/block", nil, at, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := sc.Unverified()
	before := len(w.ran)
	status, body := w.agent.run(context.Background(), &queuedCommand{ID: cmd.CmdID, Epoch: 1, Envelope: sc})
	if status != http.StatusForbidden || len(w.ran) != before {
		t.Fatalf("a removed relay ran a command: %d %s, box calls %v", status, body, w.ran[before:])
	}
}

func TestRemoved_TheHubSaying410StopsIt(t *testing.T) {
	w := newMemberWorld(t, trust.ScopeControl)
	w.hub.mu.Lock()
	w.hub.gone = true
	w.hub.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.agent.Run(ctx); !errors.Is(err, ErrRemoved) {
		t.Fatalf("Run = %v, want ErrRemoved on the hub's 410", err)
	}
	if st := w.agent.Status().State; st != StatusRemoved {
		t.Fatalf("status = %s, want %s", st, StatusRemoved)
	}
}

// A relay the owner has not signed in yet (paired, the six digits not yet
// confirmed) is not « removed »: it waits.
func TestRemoved_NotYetSignedInIsNotRemoved(t *testing.T) {
	w := newMemberWorld(t, trust.ScopeControl)
	w.bundle.Version++
	w.bundle.Relays = nil // never listed, never revoked
	w.publish()
	// A fresh relay that never saw itself in a bundle.
	w.state.Data.Bundle = trust.Signed[trust.Bundle]{}
	fresh, err := New(Config{HubURL: w.state.Data.HubURL, Handler: http.NotFoundHandler(), State: w.state, LANIP: arLANIP, Clock: w.clock.now,
		Timings: Timings{Heartbeat: time.Second, LongPoll: time.Millisecond, SnapshotEvery: time.Hour, HubTimeout: 5 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	fresh.tick(context.Background())
	if st := fresh.Status().State; st == StatusRemoved {
		t.Fatal("a relay not signed in yet was taken for a removed one")
	}
}
