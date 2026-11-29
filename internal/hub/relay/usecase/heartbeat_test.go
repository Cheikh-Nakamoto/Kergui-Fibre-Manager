package usecase

import (
	"context"
	"testing"
	"time"

	agentsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay/domain"
)

type fakeLeases struct {
	domain.LeaseRepository
	out domain.Outcome
}

func (f *fakeLeases) Heartbeat(_ context.Context, _ string, _ domain.Presence, _ domain.Report, _ time.Time,
	_ func(domain.Lease, domain.Presence, []domain.Presence) domain.Outcome) (domain.Outcome, error) {
	return f.out, nil
}

type fakeTrust struct{ TrustReader }

func (fakeTrust) GetNetwork(context.Context, string) (agentsdomain.Network, error) {
	return agentsdomain.Network{}, nil
}
func (fakeTrust) GetBundle(context.Context, string) (agentsdomain.TrustBundle, error) {
	return agentsdomain.TrustBundle{}, nil
}
func (fakeTrust) GetCredentials(context.Context, string, string) (agentsdomain.SealedCredentials, error) {
	return agentsdomain.SealedCredentials{}, nil
}
func (fakeTrust) GetPolicy(context.Context, string) (agentsdomain.RelayPolicy, error) {
	return agentsdomain.RelayPolicy{}, nil
}

// TestHeartbeat_TellsWhenTheWiFiStayedOpen: only the lease holder's word
// counts, and only 10 minutes past the window's deadline (RFC-007 D4, D9).
func TestHeartbeat_TellsWhenTheWiFiStayedOpen(t *testing.T) {
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	until := now.Add(-11 * time.Minute)
	for _, c := range []struct {
		name  string
		state domain.State
		rep   domain.Report
		want  bool
	}{
		{"the holder, 11 min past the deadline", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockWindow, WiFiLockUntil: until}, true},
		{"a standby relay", domain.StateStandby, domain.Report{WiFiLock: domain.WiFiLockWindow, WiFiLockUntil: until}, false},
		{"the holder, 5 min past it", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockWindow, WiFiLockUntil: now.Add(-5 * time.Minute)}, false},
		{"the holder, closed again", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockClosed}, false},
	} {
		var told []time.Time
		uc := Heartbeat{
			Leases: &fakeLeases{out: domain.Outcome{State: c.state, ExpiresAt: now.Add(time.Minute)}},
			Trust:  fakeTrust{}, Now: func() time.Time { return now },
			LeftOpen: func(_ context.Context, tenantID string, u time.Time) error {
				if tenantID != "t1" {
					t.Errorf("%s: told household %q", c.name, tenantID)
				}
				told = append(told, u)
				return nil
			},
		}
		if _, err := uc.Execute(context.Background(), &agentsdomain.Agent{ID: "a1", TenantID: "t1"}, c.rep); err != nil {
			t.Fatal(err)
		}
		if got := len(told) == 1 && told[0].Equal(until); got != c.want {
			t.Errorf("%s: told %v, want %v", c.name, told, c.want)
		}
	}
}

// TestHeartbeat_TellsWhenTheWiFiWasOpenedOutsideKergui (#132): the lease
// holder says since when its core finds the reserved Wi-Fi open; the
// household is told, with that time, which the alerts module claims once.
func TestHeartbeat_TellsWhenTheWiFiWasOpenedOutsideKergui(t *testing.T) {
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	since := now.Add(-time.Minute)
	for _, c := range []struct {
		name  string
		state domain.State
		rep   domain.Report
		want  bool
	}{
		{"the holder", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockOpen, WiFiFoundOpen: since}, true},
		{"a standby relay", domain.StateStandby, domain.Report{WiFiLock: domain.WiFiLockOpen, WiFiFoundOpen: since}, false},
		{"the holder, reserved", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockClosed}, false},
		{"the holder, open by choice", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockOpen}, false},
		{"the holder, a stale time on a reserved box", domain.StateActive, domain.Report{WiFiLock: domain.WiFiLockClosed, WiFiFoundOpen: since}, false},
	} {
		var told []time.Time
		uc := Heartbeat{
			Leases: &fakeLeases{out: domain.Outcome{State: c.state, ExpiresAt: now.Add(time.Minute)}},
			Trust:  fakeTrust{}, Now: func() time.Time { return now },
			FoundOpen: func(_ context.Context, tenantID string, at time.Time) error {
				if tenantID != "t1" {
					t.Errorf("%s: told household %q", c.name, tenantID)
				}
				told = append(told, at)
				return nil
			},
		}
		if _, err := uc.Execute(context.Background(), &agentsdomain.Agent{ID: "a1", TenantID: "t1"}, c.rep); err != nil {
			t.Fatal(err)
		}
		if got := len(told) == 1 && told[0].Equal(since); got != c.want {
			t.Errorf("%s: told %v, want %v", c.name, told, c.want)
		}
	}
}
