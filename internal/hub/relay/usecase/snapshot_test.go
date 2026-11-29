package usecase

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	agentsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/snapshot"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// memSnapshots keeps one snapshot per household and kind, as the table does.
type memSnapshots struct {
	mu   sync.Mutex
	rows map[[2]string]domain.Snapshot
}

func (m *memSnapshots) Put(_ context.Context, s domain.Snapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[[2]string]domain.Snapshot{}
	}
	k := [2]string{s.TenantID, s.Kind}
	if old, ok := m.rows[k]; ok && !old.AsOf.Before(s.AsOf) {
		return nil
	}
	m.rows[k] = s
	return nil
}

func (m *memSnapshots) Latest(_ context.Context, tenantID, kind string) (domain.Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[[2]string{tenantID, kind}]
	if !ok {
		return domain.Snapshot{}, domain.ErrNoSnapshot
	}
	return s, nil
}

func (m *memSnapshots) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// Issue #151: the hub keeps the last snapshot of each kind a screen opens
// on, one per household, bounded in size, and stores the relay's signed
// bytes as they came.
func TestSnapshots_OnePerKindAndHousehold(t *testing.T) {
	relay, err := trust.Generate(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	agent := &agentsdomain.Agent{ID: "relay-a", TenantID: "t1"}
	repo := &memSnapshots{}
	uc := Snapshots{Repo: repo}
	t0 := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	push := func(kind, body string, at time.Time) error {
		t.Helper()
		s, err := trust.NewSnapshot(relay, "t1", kind, "relay-a", 1, []byte(body), at)
		if err != nil {
			t.Fatal(err)
		}
		return uc.Push(context.Background(), agent, s)
	}

	for _, kind := range []string{snapshot.KindWiFiLock, snapshot.KindWiFiBlocked, snapshot.KindUsage} {
		if err := push(kind, `{"first":true}`, t0); err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if err := push(kind, `{"second":true}`, t0.Add(time.Minute)); err != nil {
			t.Fatalf("%s again: %v", kind, err)
		}
		got, err := uc.Latest(context.Background(), "t1", kind)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if !got.AsOf.Equal(t0.Add(time.Minute)) || got.AgentID != "relay-a" {
			t.Errorf("%s: kept %s by %s, want the newer one", kind, got.AsOf, got.AgentID)
		}
		// What the hub serves is what the relay signed: the app's core
		// opens it with the relay's key.
		var signed trust.SignedSnapshot
		if err := json.Unmarshal(got.Payload, &signed); err != nil {
			t.Fatalf("%s: stored payload: %v", kind, err)
		}
		open, err := signed.Open(trust.DomainSnapshot, relay.Public().SigningKey())
		if err != nil || !strings.Contains(string(open.Body), "second") {
			t.Fatalf("%s: stored %s, %v", kind, open.Body, err)
		}
	}
	if n := repo.count(); n != 3 {
		t.Fatalf("%d snapshots kept, want one per kind", n)
	}

	// A kind the hub does not know (a newer relay's) is not an error, and
	// not kept: the table stays one row per known kind.
	if err := push("something_new", `{}`, t0); err != nil {
		t.Fatalf("an unknown kind: %v, want it accepted", err)
	}
	if n := repo.count(); n != 3 {
		t.Fatalf("%d snapshots after an unknown kind, want still 3", n)
	}

	// Bounded: a snapshot over the size is refused.
	big := `"` + strings.Repeat("a", snapshot.MaxBytes) + `"`
	if err := push(snapshot.KindUsage, big, t0.Add(2*time.Minute)); !errors.Is(err, trust.ErrMalformed) {
		t.Fatalf("an oversized snapshot: %v, want ErrMalformed", err)
	}
}
