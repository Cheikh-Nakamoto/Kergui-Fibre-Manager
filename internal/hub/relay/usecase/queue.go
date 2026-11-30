package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	agentsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// Timings of the command path.
const (
	// CallerWait is how long the app's request waits for a result before
	// it is told to come back for it (RFC-005: 20 s, then 202).
	CallerWait = 20 * time.Second
	// pollInterval is the safety net behind the in-memory wake-up: with
	// several hub instances, the relay long-polling instance A does not
	// hear the channel of instance B.
	pollInterval = 2 * time.Second
)

// Waiters wakes the goroutines blocked on something: a relay long-polling
// for the next command of its household, or an app request waiting for a
// result (POST router/commands, GET router/commands/{id}?wait=, #153). It is
// in-memory on purpose — it is an optimisation, and every waiter also polls.
//
// Several requests may wait on one key at once (the POST still open while
// the app long-polls, two phones on one command): each holds the key, and it
// is dropped only when the last one lets go or a signal closes it.
type Waiters struct {
	mu sync.Mutex
	ch map[string]*waitKey
}

type waitKey struct {
	c     chan struct{}
	holds int
}

// NewWaiters builds an empty set.
func NewWaiters() *Waiters { return &Waiters{ch: map[string]*waitKey{}} }

// Wait returns a channel closed when key is signalled, and a function to
// release it. The caller must always call the release function, once.
func (w *Waiters) Wait(key string) (<-chan struct{}, func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	k, ok := w.ch[key]
	if !ok {
		k = &waitKey{c: make(chan struct{})}
		w.ch[key] = k
	}
	k.holds++
	var once sync.Once
	return k.c, func() {
		once.Do(func() {
			w.mu.Lock()
			defer w.mu.Unlock()
			k.holds--
			// Only drop the entry if it is still the one we waited on (a
			// signal in between replaced it) and nobody else holds it.
			if cur, ok := w.ch[key]; ok && cur == k && k.holds == 0 {
				delete(w.ch, key)
			}
		})
	}
}

// pending is how many keys someone waits on (tests).
func (w *Waiters) pending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.ch)
}

// Signal wakes everyone waiting on key.
func (w *Waiters) Signal(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if k, ok := w.ch[key]; ok {
		close(k.c)
		delete(w.ch, key)
	}
}

// Queue carries signed commands between the app and the household's relay.
// The hub never signs anything here: it stores the owner's bytes and hands
// them over.
type Queue struct {
	Commands domain.CommandRepository
	Leases   domain.LeaseRepository
	Waiters  *Waiters
	Now      Clock
}

// SubmitParams is one signed command, with the route it arrived on.
type SubmitParams struct {
	TenantID     string
	IssuerUserID string
	Signed       trust.SignedCommand
	Body         []byte
	// WantMethod and WantPath are what the REST route promises. The signed
	// command must match them, so a command signed for one action cannot be
	// posted to another route.
	WantMethod string
	WantPath   string
}

// Submit queues a command and returns its id.
func (q Queue) Submit(ctx context.Context, p SubmitParams) (string, error) {
	cmd, err := p.Signed.Unverified()
	if err != nil {
		return "", err
	}
	if cmd.TenantID != p.TenantID {
		return "", fmt.Errorf("%w: the command is signed for another household", trust.ErrTenant)
	}
	if cmd.Method != p.WantMethod || cmd.Path != p.WantPath {
		return "", fmt.Errorf("%w: the command is signed for %s %s", trust.ErrScope, cmd.Method, cmd.Path)
	}
	if cmd.BodySHA256 != trust.BodyDigest(p.Body) {
		return "", trust.ErrBodyMismatch
	}
	now := q.Now().UTC()
	if !now.Before(cmd.ExpiresAt) {
		return "", trust.ErrExpired
	}
	envelope, err := json.Marshal(p.Signed)
	if err != nil {
		return "", fmt.Errorf("relay: encode command: %w", err)
	}
	c := &domain.Command{
		// The signed cmd_id is the command's identity everywhere: the
		// queue row, the URL the app polls, and the id the relay signs
		// its result under.
		ID:           cmd.CmdID,
		TenantID:     p.TenantID,
		IssuerUserID: p.IssuerUserID,
		Envelope:     envelope,
		Body:         p.Body,
		Method:       cmd.Method,
		Path:         cmd.Path,
		CreatedAt:    now,
		ExpiresAt:    cmd.ExpiresAt,
	}
	if err := q.Commands.Enqueue(ctx, c); err != nil {
		return "", err
	}
	q.Waiters.Signal(tenantKey(p.TenantID))
	return c.ID, nil
}

// NextFor is the relay's long poll: it returns the next command for the
// lease holder, or nil when the wait runs out.
//
// Only the lease holder is served. A relay that lost the lease but is still
// polling gets ErrNotLeaseHolder rather than a command it would be refused
// the right to report on.
//
// The lease is judged at the start of the wait (RFC-005, design rule 1). One that
// lapses or moves while the relay waits ends the wait with "nothing to do",
// not a refusal: the relay heartbeats next and learns where it stands, rather
// than standing down for a whole beat over a lease it may still renew.
func (q Queue) NextFor(ctx context.Context, agent *agentsdomain.Agent, wait time.Duration) (*domain.Command, error) {
	// The wait is real time, whatever clock judges the lease.
	deadline := time.Now().Add(wait)
	key := tenantKey(agent.TenantID)
	for first := true; ; first = false {
		lease, err := q.Leases.Current(ctx, agent.TenantID)
		if err != nil {
			return nil, err
		}
		if !lease.Held(q.Now()) || lease.AgentID != agent.ID {
			if first {
				return nil, domain.ErrNotLeaseHolder
			}
			return nil, nil
		}
		cmd, err := q.Commands.Claim(ctx, agent.TenantID, agent.ID, lease.Epoch, q.Now().UTC())
		if err == nil {
			return cmd, nil
		}
		if err != domain.ErrNoCommand {
			return nil, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, nil
		}
		woken, release := q.Waiters.Wait(key)
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-woken:
		case <-time.After(min(left, pollInterval)):
		}
		release()
	}
}

// Complete records a relay's signed result and wakes the caller waiting on
// it.
func (q Queue) Complete(ctx context.Context, agent *agentsdomain.Agent, cmdID string, result trust.SignedResult) error {
	lease, err := q.Leases.Current(ctx, agent.TenantID)
	if err != nil {
		return err
	}
	if lease.AgentID != agent.ID {
		return domain.ErrNotLeaseHolder
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return fmt.Errorf("relay: encode result: %w", err)
	}
	if err := q.Commands.Complete(ctx, agent.TenantID, cmdID, agent.ID, lease.Epoch, raw, q.Now().UTC()); err != nil {
		return err
	}
	q.Waiters.Signal(commandKey(cmdID))
	return nil
}

// AwaitResult blocks until the command is finished or wait runs out, and
// returns it as it then stands. The POST that queued it waits CallerWait;
// GET router/commands/{id}?wait= is the app's long poll on it (#153), and
// either returns the moment the relay's result is in.
//
// The wait is real time, whatever clock judges the command (as in NextFor).
// It ends with the caller's context too: a phone that hangs up leaves no
// goroutine and no waiter behind.
func (q Queue) AwaitResult(ctx context.Context, tenantID, cmdID string, wait time.Duration) (*domain.Command, error) {
	deadline := time.Now().Add(wait)
	key := commandKey(cmdID)
	for {
		c, err := q.Commands.ByID(ctx, tenantID, cmdID)
		if err != nil {
			return nil, err
		}
		if c.Status == domain.StatusDone || c.Status == domain.StatusExpired {
			return c, nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			return c, nil
		}
		woken, release := q.Waiters.Wait(key)
		select {
		case <-ctx.Done():
			release()
			return nil, ctx.Err()
		case <-woken:
		case <-time.After(min(left, pollInterval)):
		}
		release()
	}
}

// Status returns one command and its result.
func (q Queue) Status(ctx context.Context, tenantID, cmdID string) (*domain.Command, error) {
	return q.Commands.ByID(ctx, tenantID, cmdID)
}

func tenantKey(tenantID string) string { return "tenant:" + tenantID }
func commandKey(cmdID string) string   { return "command:" + cmdID }
