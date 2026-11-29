package e2e

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// TestE2E_RemovedRelayStopsAndTheOtherTakesOver is « Retirer ce relais »
// (#138) end to end, with two real relays (internal/agent) on the mock box:
// the owner signs a bundle without the one holding the box, its key revoked,
// and removes it on the hub. The removed relay stops on its next contact
// (Run ends with ErrRemoved), never logs in to the box again, and the other
// relay takes the box and runs the owner's next block.
func TestE2E_RemovedRelayStopsAndTheOtherTakesOver(t *testing.T) {
	w := newWorldWith(t, failoverTimings)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w.owner.registerNetwork(w.boxPin)
	w.owner.publishBundle(w.boxPin)

	type running struct {
		state agent.StateData
		done  chan error
	}
	relays := map[string]running{}
	var order []agent.StateData
	for _, ip := range []string{"192.168.1.50", "192.168.1.51"} {
		state, res, err := agent.Enroll(ctx, w.hub.URL, w.owner.invite("pc"), "banc de test", "pc", http.DefaultClient)
		if err != nil {
			t.Fatalf("Enroll: %v", err)
		}
		if res.Code != trust.PairingCode(w.owner.keys.Public(), relayPublic(t, state)) {
			t.Fatal("the two pairing codes differ")
		}
		handler, vlt := newRouterAPI(t, w.boxURL, w.boxPin)
		ag := w.newAgent(state, ip, handler, vlt)
		done := make(chan error, 1)
		go func() { done <- ag.Run(ctx) }()
		relays[state.AgentID] = running{state: state, done: done}
		order = append(order, state)
	}
	w.owner.publishBundle(w.boxPin, trustRelay(order[0], "pc", t), trustRelay(order[1], "pc", t))
	for _, r := range order {
		w.owner.sealCredentials(r.AgentID, relayPublic(t, r).X25519)
	}

	before := waitForSettledHolder(t, w)
	removed, ok := relays[before.holder]
	if !ok {
		t.Fatalf("the lease is held by %s, which is neither relay", before.holder)
	}
	var kept agent.StateData
	for id, r := range relays {
		if id != before.holder {
			kept = r.state
		}
	}

	// « Retirer ce relais »: the bundle without it, its key revoked, then
	// the hub cuts its token and frees its lease.
	b := trust.Bundle{
		TenantID: w.owner.tenantID, IssuedAt: time.Now().UTC(), Owner: w.owner.keys.Public(),
		Network: trust.Network{SSIDs: []string{"MonWiFi-2G"}, RouterPin: w.boxPin},
		Relays:  []trust.Relay{trustRelay(removed.state, "pc", t), trustRelay(kept, "pc", t)},
	}
	if _, err := b.RemoveRelay(removed.state.AgentID); err != nil {
		t.Fatal(err)
	}
	w.owner.version++
	b.Version = w.owner.version
	signed, err := trust.Sign(w.owner.keys, trust.DomainBundle, b)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := w.owner.call("PUT", w.owner.tenantPath("trust-bundle"), map[string]any{"payload": signed.Payload, "sig": signed.Sig}); code != http.StatusNoContent {
		t.Fatalf("PUT trust-bundle = %d %v", code, body)
	}
	if code, body := w.owner.call("DELETE", w.owner.tenantPath("agents/"+removed.state.AgentID), nil); code != http.StatusNoContent {
		t.Fatalf("DELETE agent = %d %v", code, body)
	}

	select {
	case err := <-removed.done:
		if !errors.Is(err, agent.ErrRemoved) {
			t.Fatalf("the removed relay stopped with %v, want ErrRemoved", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the removed relay did not stop")
	}

	after := waitForLease(t, w, func(l lease) bool { return l.holder == kept.AgentID })
	if after.holder != kept.AgentID {
		t.Fatalf("the lease went to %s, want the relay kept", after.holder)
	}
	code, body := w.owner.block(targetMAC)
	if code == http.StatusAccepted {
		code = waitForCommandDone(t, w, str(body, "commandId"))
	}
	if code != http.StatusOK {
		t.Fatalf("the relay kept did not act: block answered %d %v", code, body)
	}
	if !w.box.Blocked(targetMAC) {
		t.Fatal("the block did not reach the box")
	}
	// The kept relay logged in once to take over; the removed one never
	// came back.
	logins := w.box.Logins()
	time.Sleep(3 * failoverTimings.Heartbeat)
	if got := w.box.Logins(); got != logins {
		t.Errorf("the box saw %d more logins after the take-over", got-logins)
	}
	select {
	case err := <-relays[kept.AgentID].done:
		t.Fatalf("the relay kept stopped: %v", err)
	default:
	}
}
