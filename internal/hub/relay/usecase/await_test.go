package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	agentsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// The app's long poll on one command (#153): GET router/commands/{id}?wait=
// holds the request until the relay's result is in or the wait runs out,
// through Queue.AwaitResult, the same wait POST router/commands has used.

// oneCommand is a queue holding one command, which Complete marks done.
type oneCommand struct {
	mu  sync.Mutex
	cmd domain.Command
}

func (q *oneCommand) Enqueue(context.Context, *domain.Command) error { return nil }
func (q *oneCommand) Claim(context.Context, string, string, int64, time.Time) (*domain.Command, error) {
	return nil, domain.ErrNoCommand
}
func (q *oneCommand) Complete(_ context.Context, _, id, agentID string, epoch int64, result json.RawMessage, now time.Time) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id != q.cmd.ID {
		return domain.ErrNoCommand
	}
	q.cmd.Status, q.cmd.AgentID, q.cmd.Epoch, q.cmd.Result, q.cmd.DoneAt = domain.StatusDone, agentID, epoch, result, &now
	return nil
}
func (q *oneCommand) ByID(_ context.Context, _, id string) (*domain.Command, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if id != q.cmd.ID {
		return nil, domain.ErrNoCommand
	}
	c := q.cmd
	return &c, nil
}
func (q *oneCommand) Expire(context.Context, time.Time) (int, error) { return 0, nil }

// A clock frozen well in the past: the queue's clock judges the command and
// the lease, never how long a request stays open.
var frozen = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func awaitQueue() (Queue, *agentsdomain.Agent) {
	relay := &agentsdomain.Agent{ID: "relay-a", TenantID: "t1"}
	leases := &leaseScript{leases: []domain.Lease{{TenantID: "t1", AgentID: "relay-a", Epoch: 4, ExpiresAt: frozen.Add(time.Minute)}}}
	cmds := &oneCommand{cmd: domain.Command{ID: "c1", TenantID: "t1", Status: domain.StatusDelivered, ExpiresAt: frozen.Add(time.Minute)}}
	return Queue{Commands: cmds, Leases: leases, Waiters: NewWaiters(), Now: func() time.Time { return frozen }}, relay
}

func TestAwaitResult_AnswersAsSoonAsTheResultIsIn(t *testing.T) {
	q, relay := awaitQueue()
	go func() {
		time.Sleep(30 * time.Millisecond)
		_ = q.Complete(context.Background(), relay, "c1", trust.SignedResult{Payload: []byte("p"), Sig: []byte("s")})
	}()
	start := time.Now()
	cmd, err := q.AwaitResult(context.Background(), "t1", "c1", 10*time.Second)
	took := time.Since(start)
	if err != nil || cmd.Status != domain.StatusDone {
		t.Fatalf("AwaitResult = %v, %v; want the done command", cmd, err)
	}
	// Woken by the result, not by the 2 s safety poll.
	if took > pollInterval/2 {
		t.Errorf("answered after %v: the result did not wake the wait", took)
	}
}

func TestAwaitResult_KeepsTheWaitAskedFor(t *testing.T) {
	q, _ := awaitQueue()
	const wait = 150 * time.Millisecond
	start := time.Now()
	cmd, err := q.AwaitResult(context.Background(), "t1", "c1", wait)
	took := time.Since(start)
	if err != nil || cmd.Status != domain.StatusDelivered {
		t.Fatalf("AwaitResult = %v, %v; want the command still on its way", cmd, err)
	}
	if took < wait {
		t.Errorf("answered after %v, before the %v asked for (the frozen clock cut it short)", took, wait)
	}
	if took > wait+pollInterval/2 {
		t.Errorf("answered after %v, long past the %v asked for", took, wait)
	}
}

func TestAwaitResult_UnknownCommand(t *testing.T) {
	q, _ := awaitQueue()
	if _, err := q.AwaitResult(context.Background(), "t1", "nope", time.Second); !errors.Is(err, domain.ErrNoCommand) {
		t.Fatalf("AwaitResult = %v, want ErrNoCommand", err)
	}
}

// TestAwaitResult_LeavesNothingBehind: however the wait ends — the result,
// the wait running out, the phone hanging up — the goroutine returns and no
// waiter stays registered.
func TestAwaitResult_LeavesNothingBehind(t *testing.T) {
	endings := map[string]func(q Queue, relay *agentsdomain.Agent, cancel context.CancelFunc){
		"result": func(q Queue, relay *agentsdomain.Agent, _ context.CancelFunc) {
			_ = q.Complete(context.Background(), relay, "c1", trust.SignedResult{Payload: []byte("p"), Sig: []byte("s")})
		},
		"hang up":  func(_ Queue, _ *agentsdomain.Agent, cancel context.CancelFunc) { cancel() },
		"wait out": func(Queue, *agentsdomain.Agent, context.CancelFunc) {},
	}
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			before := runtime.NumGoroutine()
			q, relay := awaitQueue()
			const waiters = 20
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var wg sync.WaitGroup
			for range waiters {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, _ = q.AwaitResult(ctx, "t1", "c1", 200*time.Millisecond)
				}()
			}
			waitFor(t, func() bool { return q.Waiters.pending() == 1 }, "the waits to register")
			end(q, relay, cancel)
			ended := make(chan struct{})
			go func() { wg.Wait(); close(ended) }()
			select {
			case <-ended:
			case <-time.After(2 * time.Second):
				t.Fatal("the waits did not end")
			}
			if n := q.Waiters.pending(); n != 0 {
				t.Errorf("%d waiter(s) left registered", n)
			}
			waitFor(t, func() bool { return runtime.NumGoroutine() <= before }, "the goroutines to return")
		})
	}
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestAwaitResult_OneWaitEndingDoesNotDeafenAnother: two requests wait on
// the same command (the POST still open while the app long-polls, two
// phones); the first one to give up must not unhook the other from the
// result's wake-up.
func TestAwaitResult_OneWaitEndingDoesNotDeafenAnother(t *testing.T) {
	q, relay := awaitQueue()
	short := make(chan struct{})
	go func() {
		_, _ = q.AwaitResult(context.Background(), "t1", "c1", 20*time.Millisecond)
		close(short)
	}()
	type out struct {
		cmd  *domain.Command
		err  error
		took time.Duration
	}
	long := make(chan out, 1)
	start := time.Now()
	go func() {
		c, err := q.AwaitResult(context.Background(), "t1", "c1", 10*time.Second)
		long <- out{c, err, time.Since(start)}
	}()
	<-short
	time.Sleep(10 * time.Millisecond) // the short wait has released its hold
	completed := time.Now()
	if err := q.Complete(context.Background(), relay, "c1", trust.SignedResult{Payload: []byte("p"), Sig: []byte("s")}); err != nil {
		t.Fatal(err)
	}
	got := <-long
	if got.err != nil || got.cmd.Status != domain.StatusDone {
		t.Fatalf("AwaitResult = %v, %v; want the done command", got.cmd, got.err)
	}
	if late := time.Since(completed); late > pollInterval/2 {
		t.Errorf("the long wait heard the result %v after it was in: the short one unhooked it", late)
	}
}
