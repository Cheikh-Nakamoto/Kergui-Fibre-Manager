package mobilecore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
)

// The relay policy (RFC-006, #36). The household's relay enforces
// auto-reject 24/7 only once the owner has told it to: the rule as it stands
// on the owner's phone (on/off, since when, the devices accepted there) and
// the entitlement token that pays for it, signed with the owner's key so the
// hub that carries it can neither turn the rule on nor shorten the accepted
// list. Everything in it is read here, from the core's own database and
// gate: JS passes the hub's answers in and PUTs what comes out.

// SignRelayPolicy signs the household's next relay policy and returns it as
// {"payload", "sig", "version"}, the body of PUT …/relay-policy, or "" when
// there is nothing to send:
//   - the demo runs: its rule is not the household's;
//   - bundle (the hub's GET trust-bundle answer) is empty, is not signed by
//     this phone's owner key, or is for another household: this phone is not
//     the owner, and a relay would refuse its signature anyway;
//   - current (the hub's GET relay-policy answer, "" for none) is this
//     owner's and already says the same thing.
//
// The version is one above both the hub's and the last one this phone
// signed, and is kept in the vault before the policy is returned.
func (c *Core) SignRelayPolicy(tenantID, bundle, current string) (string, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return "", errors.New("mobilecore: a relay policy needs a household")
	}
	c.mu.RLock()
	demo := c.demo != nil
	c.mu.RUnlock()
	if demo || strings.TrimSpace(bundle) == "" {
		return "", nil
	}
	var b signedJSON
	if err := json.Unmarshal([]byte(bundle), &b); err != nil {
		return "", fmt.Errorf("mobilecore: trust bundle: %w", err)
	}
	var cur signedJSON
	if strings.TrimSpace(current) != "" {
		if err := json.Unmarshal([]byte(current), &cur); err != nil {
			return "", fmt.Errorf("mobilecore: current relay policy: %w", err)
		}
	}

	rule, err := c.relayRule()
	if err != nil {
		return "", err
	}
	c.gate.mu.Lock()
	token := c.gate.token
	c.gate.mu.Unlock()

	c.ownerMu.Lock()
	defer c.ownerMu.Unlock()
	st, id, err := c.loadOwner()
	if err != nil {
		return "", err
	}
	owned, err := trust.Signed[trust.Bundle]{Payload: b.Payload, Sig: b.Sig}.Open(trust.DomainBundle, id.Public().SigningKey())
	if err != nil || owned.TenantID != tenantID {
		return "", nil
	}
	window := c.relayWindow(owned.Network.RouterPin)
	wish := c.relayIntent(owned.Network.RouterPin)

	stored := cur.Version
	if len(cur.Payload) > 0 {
		signed := trust.Signed[trust.Policy]{Payload: cur.Payload, Sig: cur.Sig}
		if p, err := signed.Unverified(); err == nil && p.Version > stored {
			stored = p.Version
		}
		if p, err := signed.Open(trust.DomainPolicy, id.Public().SigningKey()); err == nil &&
			p.TenantID == tenantID && p.Entitlement == token && sameRule(p.AutoReject, rule) && sameWindow(p.WiFiWindow, window) &&
			sameIntent(p.WiFiIntent, wish) {
			return "", nil
		}
	}

	now := c.gate.now()
	p := trust.Policy{
		TenantID: tenantID, Version: max(stored, st.PolicyVersion) + 1, IssuedAt: now.UTC(),
		AutoReject: rule, Entitlement: token, WiFiWindow: window, WiFiIntent: wish,
	}
	signed, err := trust.Sign(id, trust.DomainPolicy, p)
	if err != nil {
		return "", err
	}
	// Kept before it is handed out, as for the bundle: a crash after the
	// upload must not let the next policy reuse this version.
	next := *st
	next.PolicyVersion = p.Version
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	if err := c.saveOwner(ctx, &next); err != nil {
		return "", err
	}
	*st = next
	c.log.Infof("owner: relay policy v%d signed (auto-reject %t, %d accepted, token %t, add window %t, reserved %t)",
		p.Version, rule.Enabled, len(rule.Accepted), token != "", window != nil, wish != nil && wish.Reserved)
	out, err := json.Marshal(signedJSON{Payload: signed.Payload, Sig: signed.Sig, Version: p.Version})
	return string(out), err
}

// relayRule is the auto-reject rule of the box the core is pointed at, as
// the relay policy carries it: the accepted MACs sorted, so the same rule
// always reads the same.
func (c *Core) relayRule() (trust.AutoRejectPolicy, error) {
	c.mu.RLock()
	base := c.routerURL
	c.mu.RUnlock()
	if base == "" {
		return trust.AutoRejectPolicy{}, errors.New("mobilecore: not configured (call Configure first)")
	}
	if c.svc.AutoReject == nil {
		return trust.AutoRejectPolicy{}, domain.ErrNotImplemented
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	st, err := c.svc.AutoReject.Status(ctx, base)
	if err != nil {
		return trust.AutoRejectPolicy{}, err
	}
	rule := trust.AutoRejectPolicy{Enabled: st.Settings.Enabled, Since: st.Settings.Since.UTC()}
	for _, d := range st.Devices {
		if d.State == domain.AutoRejectAccepted {
			rule.Accepted = append(rule.Accepted, d.MAC.String())
		}
	}
	sort.Strings(rule.Accepted)
	return rule, nil
}

func sameRule(a, b trust.AutoRejectPolicy) bool {
	x, y := slices.Clone(a.Accepted), slices.Clone(b.Accepted)
	sort.Strings(x)
	sort.Strings(y)
	return a.Enabled == b.Enabled && a.Since.Equal(b.Since) && slices.Equal(x, y)
}

// relayWindow is the reserved Wi-Fi's add window this core opened on the box
// it points at (RFC-007 D9), for the household's relay: box (the bundle's
// box), the networks it opened, its start and deadline, extensions included.
// The relay closes those networks again at the deadline and accepts a
// WhatsApp « OK » only for a device it saw arrive during it. Nil when none
// runs, or the core cannot say.
func (c *Core) relayWindow(box string) *trust.WiFiWindow {
	c.mu.RLock()
	base, demo := c.routerURL, c.demo != nil
	c.mu.RUnlock()
	if base == "" || demo || c.wifiLock == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	intent, err := c.wifiLock.WiFiLockIntent(ctx, usecase.RouterID(base))
	if err != nil || !intent.Closed || !intent.WindowOpen(c.clock.Now()) {
		return nil
	}
	start := intent.WindowStart
	if start.IsZero() {
		start = intent.WindowUntil.Add(-domain.WiFiWindowStep)
	}
	return &trust.WiFiWindow{Box: box, APs: intent.ClosedAPs(), Start: start.UTC(), Until: intent.WindowUntil.UTC()}
}

func sameWindow(a, b *trust.WiFiWindow) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Box == b.Box && a.Start.Equal(b.Start) && a.Until.Equal(b.Until) && slices.Equal(a.APs, b.APs)
}

// relayIntent is the household's wish for the Wi-Fi of the box the core
// points at (RFC-007 D9, #132), for the household's relay: reserved or open,
// its networks, since when. The relay keeps the later of its own and this
// one, so it tells a box opened outside Kergui, and knows what « Le
// refermer » reserves again. Nil when the household never set one, or the
// core cannot say.
func (c *Core) relayIntent(box string) *trust.WiFiIntent {
	c.mu.RLock()
	base, demo := c.routerURL, c.demo != nil
	c.mu.RUnlock()
	if base == "" || demo || c.wifiLock == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
	defer cancel()
	intent, err := c.wifiLock.WiFiLockIntent(ctx, usecase.RouterID(base))
	if err != nil || intent.Since.IsZero() {
		return nil
	}
	return &trust.WiFiIntent{Box: box, Reserved: intent.Closed, HouseholdAPs: intent.HouseholdAPs,
		VisitorAPs: intent.VisitorAPs, VisitorsClosed: intent.VisitorsClosed, Networks: intent.Networks, Since: intent.Since.UTC()}
}

func sameIntent(a, b *trust.WiFiIntent) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Box == b.Box && a.Reserved == b.Reserved && a.VisitorsClosed == b.VisitorsClosed && a.Since.Equal(b.Since) &&
		slices.Equal(a.HouseholdAPs, b.HouseholdAPs) && slices.Equal(a.VisitorAPs, b.VisitorAPs) &&
		slices.Equal(a.Networks, b.Networks)
}
