package trust

import (
	"errors"
	"testing"
)

// « Retirer ce relais » (#138): the owner signs a bundle without the relay,
// and with its key in Revoked, so a relay, a phone or a hub still holding an
// older bundle refuses it by name. Pairing the same key again lifts it.

func TestRemoveRelay_DropsItAndRevokesItsKey(t *testing.T) {
	b, _ := ownerBundle(t)
	pc, phone := mustID(t), mustID(t)
	b.Relays = []Relay{
		{AgentID: "agent-pc", Kind: "pc", Keys: pc.Public(), Label: "PC du salon", MACs: []string{"02:00:00:00:00:99"}},
		{AgentID: "agent-phone", Kind: "phone", Keys: phone.Public()},
	}
	held := b.Relays

	keyID, err := b.RemoveRelay("agent-pc")
	if err != nil {
		t.Fatal(err)
	}
	if keyID != pc.KeyID() {
		t.Errorf("removed key = %s, want the PC's %s", keyID, pc.KeyID())
	}
	if _, ok := b.Relay("agent-pc"); ok {
		t.Error("the removed relay is still in the bundle")
	}
	if _, ok := b.RelayByKeyID(pc.KeyID()); ok {
		t.Error("the removed relay's key still finds a relay")
	}
	if !b.isRevoked(pc.KeyID()) {
		t.Error("the removed relay's key is not listed as revoked")
	}
	if b.IsProtected("02:00:00:00:00:99") {
		t.Error("the removed relay's MAC is still protected")
	}
	if _, ok := b.Relay("agent-phone"); !ok {
		t.Error("the other relay went with it")
	}
	// The slice the bundle was built from is not changed under its holder.
	if len(held) != 2 || held[0].AgentID != "agent-pc" {
		t.Errorf("the stored bundle's relays were changed in place: %+v", held)
	}

	if _, err := b.RemoveRelay("agent-pc"); !errors.Is(err, ErrMalformed) {
		t.Errorf("removing it twice = %v, want ErrMalformed (no such relay)", err)
	}
	if _, err := b.RemoveRelay(""); !errors.Is(err, ErrMalformed) {
		t.Errorf("removing no relay = %v, want ErrMalformed", err)
	}
}

func TestPutRelay_PairsAgainAndLiftsTheRevocation(t *testing.T) {
	b, _ := ownerBundle(t)
	pc := mustID(t)
	b.PutRelay(Relay{AgentID: "agent-pc", Kind: "pc", Keys: pc.Public(), Label: "PC"})
	if _, err := b.RemoveRelay("agent-pc"); err != nil {
		t.Fatal(err)
	}

	b.PutRelay(Relay{AgentID: "agent-pc-2", Kind: "pc", Keys: pc.Public(), Label: "PC"})
	if b.isRevoked(pc.KeyID()) {
		t.Error("pairing the key again left it revoked")
	}
	if r, ok := b.RelayByKeyID(pc.KeyID()); !ok || r.AgentID != "agent-pc-2" {
		t.Errorf("relay after pairing again = %+v, %v", r, ok)
	}
	// Putting a relay under an id it already has replaces it.
	b.PutRelay(Relay{AgentID: "agent-pc-2", Kind: "pc", Keys: pc.Public(), Label: "Ordi"})
	if len(b.Relays) != 1 || b.Relays[0].Label != "Ordi" {
		t.Errorf("relays = %+v, want one, renamed", b.Relays)
	}
}

func TestRemovedRelay_ResultsAndSnapshotsAreRefused(t *testing.T) {
	h := newHousehold(t, func(b *Bundle) {
		if _, err := b.RemoveRelay("agent-1"); err != nil {
			t.Fatal(err)
		}
	})
	sr, err := NewResult(h.relay, tenant, "cmd-1", 7, 200, []byte(`{}`), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.v.VerifyResult(sr, "cmd-1"); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("a removed relay's result = %v, want ErrUnknownKey", err)
	}
	ss, err := NewSnapshot(h.relay, tenant, "devices", "agent-1", 7, []byte(`[]`), now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.v.VerifySnapshot(ss); !errors.Is(err, ErrUnknownKey) {
		t.Errorf("a removed relay's snapshot = %v, want ErrUnknownKey", err)
	}
}

// A bundle that lists a relay whose key it also revokes (a hand-made one, or
// a removal that raced a rename) does not trust that relay.
func TestRelayLookup_SkipsARevokedKey(t *testing.T) {
	b, _ := ownerBundle(t)
	pc := mustID(t)
	b.Relays = []Relay{{AgentID: "agent-pc", Kind: "pc", Keys: pc.Public()}}
	b.Revoked = []string{pc.KeyID()}
	if _, ok := b.Relay("agent-pc"); ok {
		t.Error("Relay found a relay whose key is revoked")
	}
	if _, ok := b.RelayByKeyID(pc.KeyID()); ok {
		t.Error("RelayByKeyID found a relay whose key is revoked")
	}
}
