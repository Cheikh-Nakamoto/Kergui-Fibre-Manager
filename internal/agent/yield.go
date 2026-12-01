package agent

import (
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// « Proprio prioritaire » (issue #94). The box keeps one admin session. At
// home the owner's app talks to the box directly, and its session wins: it
// evicts the relay's (the adapter's preempt). The relay then yields instead
// of evicting the owner back:
//
//   - it never preempts a session the box names with another address than
//     its own: its own stale session (each call logs in again) it still
//     evicts, as before;
//   - having yielded, it pauses: it keeps its heartbeat, its lease and its
//     long poll, so the hub still hears it and nobody else takes the box, but
//     it does no box work (snapshots, auto-reject, a member's command) until
//     a backoff has run out; then one login tells whether the box is free;
//   - a write the owner signed that reaches it through the hub takes the box
//     back at once, evicting what the owner left open: a write must apply.
//   - a read the owner signed does not (#144): the app can reach the relay
//     while the phone is at home (a missed « at home » probe), and taking
//     the box back would evict the very owner who asked, who takes it back
//     on their next local read: the ping-pong. The relay answers it from
//     what it last read of the box, dated (served_from "snapshot", as_of).
//     A read it has no copy of, or one waiting once DefaultOwnerLook has
//     run since it yielded, makes it look at the box: one login that evicts
//     nobody. A free box (the owner really left) ends the pause and the read
//     is answered fresh; the owner still there renews the pause.
//
// So the two never fight: Kergui decides for the owner who is on the box,
// not by the path a command took. The owner at home always keeps the box,
// the owner away gets the relay (at once for a write, within DefaultOwnerLook
// for a read once the box let their old session go), and a paused relay is
// "paused", not "offline".

// ErrOwnerAtHome refuses a command that is not the owner's while the relay
// has yielded the box to the owner's own session.
var ErrOwnerAtHome = errors.New("agent: the owner is using the box at home, the relay is paused")

// DefaultYieldBackoff is how long a relay that yielded leaves the box alone
// before it looks again: a few owner polls, so it does not log in beside an
// owner who is still there every round.
const DefaultYieldBackoff = 2 * time.Minute

// DefaultOwnerLook is how soon an owner's read waiting on a paused relay
// makes it look at the box again (#144), well inside the backoff: the owner
// who left gets fresh data within half a minute of the box letting their old
// session go, and the owner at home costs the box one login, which evicts
// nobody, every half minute at most.
const DefaultOwnerLook = 30 * time.Second

// Yield is the relay's box-session policy. The adapter asks it before
// evicting another session (port.RouterOptions.Preempt = AllowPreempt); the
// relay loop reads it to pause. It is built before the handler the relay
// runs on (NewYield) and handed to the agent in Config.Yield, because the
// router options are fixed before the agent exists.
type Yield struct {
	mu      sync.Mutex
	lanIP   string
	now     func() time.Time
	backoff time.Duration
	log     port.Logger

	// until is when the relay looks at the box again; zero when it does
	// not yield.
	until  time.Time
	holder string
	// at is when it last yielded, yields how many times it did: an owner's
	// read tells from them whether the box answered it or the owner did.
	at     time.Time
	yields int
	// force counts the owner commands running: they take the box back.
	force int
	// announced is true between the INFO line that says the pause began and
	// the one that says it ended (#158): one line each, not one per round.
	announced bool
}

// NewYield returns a policy that yields to nobody until the agent sets it
// up (New does).
func NewYield() *Yield { return &Yield{} }

func (y *Yield) setup(lanIP string, now func() time.Time, backoff time.Duration, log port.Logger) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.lanIP, y.now, y.backoff, y.log = strings.TrimSpace(lanIP), now, backoff, log
}

// AllowPreempt is port.RouterOptions.Preempt for the relay: true evicts the
// session the box names, false yields to it.
func (y *Yield) AllowPreempt(holder string) bool {
	if y == nil {
		return true
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.force > 0 || y.now == nil {
		return true
	}
	// Without its own address the relay cannot tell its own stale session
	// from someone else's; yielding then would lock it out of the box for
	// good, so it keeps the old behaviour.
	ip := holderIP(holder)
	if y.lanIP == "" || ip == "" || ip == y.lanIP {
		return true
	}
	if !y.announced && y.log != nil {
		y.log.Infof("agent: the box is in use by %s (the owner at home), the relay yields and pauses", holder)
	}
	y.announced = true
	y.at = y.now()
	y.until = y.at.Add(y.backoff)
	y.holder = holder
	y.yields++
	return false
}

// Paused reports whether the relay leaves the box alone right now, and to
// whom it yielded.
func (y *Yield) Paused() (bool, string) {
	if y == nil {
		return false, ""
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.pausedLocked(), y.holder
}

func (y *Yield) pausedLocked() bool {
	return y.force == 0 && y.now != nil && !y.until.IsZero() && y.now().Before(y.until)
}

// takeBack runs an owner's write: the box is taken back whoever holds it,
// and the pause ends. The returned func ends the command.
func (y *Yield) takeBack() (done func()) {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.pausedLocked() && y.log != nil {
		y.log.Infof("agent: a write from the owner came through the hub, it must apply: taking the box back")
	}
	y.force++
	y.until, y.holder, y.announced = time.Time{}, "", false
	return func() {
		y.mu.Lock()
		y.force--
		y.mu.Unlock()
	}
}

// lookDue reports whether an owner's read should look at the box rather than
// be answered from the last read: DefaultOwnerLook (the backoff if shorter)
// has run since the relay last yielded.
func (y *Yield) lookDue() bool {
	if y == nil {
		return true
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.now == nil || y.at.IsZero() {
		return true
	}
	look := DefaultOwnerLook
	if y.backoff > 0 && y.backoff < look {
		look = y.backoff
	}
	return y.now().Sub(y.at) >= look
}

// mark is how many times the relay has yielded: an owner's read compares it
// before and after reaching the box, to tell whether the owner held it.
func (y *Yield) mark() int {
	if y == nil {
		return 0
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.yields
}

// carryOn ends the pause: an owner's read found the box free, the owner's
// session is gone (#144).
func (y *Yield) carryOn() {
	if y == nil {
		return
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if !y.pausedLocked() {
		return
	}
	if y.log != nil {
		y.log.Infof("agent: the owner's session has left the box (%s), the relay carries on", y.holder)
	}
	y.until, y.holder, y.announced = time.Time{}, "", false
}

// settled is called once the relay read the box again without meeting the
// owner: if a pause was announced, it says it is over (#158). It stays quiet
// while the owner is still there, whatever the number of looks.
func (y *Yield) settled() {
	if y == nil {
		return
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if !y.announced || y.pausedLocked() {
		return
	}
	y.announced = false
	if y.log != nil {
		y.log.Infof("agent: the box is free again, the relay carries on")
	}
}

// holderIP reads the address out of the box's name for a session,
// "192.168.1.17(user)"; "" when it carries none.
func holderIP(holder string) string {
	h := strings.TrimSpace(holder)
	if i := strings.IndexByte(h, '('); i >= 0 {
		h = strings.TrimSpace(h[:i])
	}
	if net.ParseIP(h) == nil {
		return ""
	}
	return h
}
