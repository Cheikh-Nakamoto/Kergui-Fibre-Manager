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
//     it does no box work (snapshots, auto-reject, the reserved Wi-Fi, a
//     member's command) until a backoff has run out; then one probe, a single
//     call that only asks whether the box is free (probeRoute), tells it
//     (#158, #168). The relay's own rounds never take the box back (#144);
//   - a command the owner signed that reaches it through the hub, a read as
//     much as a write, takes the box back at once, evicting what the owner
//     left open (#168). The owner's phone at home talks to the box itself,
//     never through the relay: a command that came by the hub says the
//     owner is not on the LAN, and the session they left open would
//     otherwise hold the relay off for the ~5 min 30 the box takes to drop
//     it. Only the hub's long poll (serveOne → execute) brings such a
//     command; the relay's own reads (a.read, a.call) never take the box;
//   - one exception keeps #144's ping-pong away: the app may reach the relay
//     by mistake from home (a missed « at home » probe, #143). If the
//     owner's session takes the box again within DefaultHomeProof of a
//     command that took it back, the phone is at home: for DefaultHomeHold
//     after that ping-pong, or until the box is free again if sooner, the
//     owner's reads are answered from what the relay last read, dated
//     (served_from "snapshot", as_of), and leave the owner's session alone.
//     The verdict is not kept beyond the hold: it says where the phone was
//     at one moment, and the phone leaves (2026-12-02: a sticky verdict
//     served the owner who had left old data for the ~5 min the box kept
//     their session). Once the hold has run out, the owner's read through
//     the hub takes the box back again; a phone still at home takes it
//     again and re-arms the hold, so it is evicted at most once per hold. A read it has no copy of, or one waiting once
//     DefaultOwnerLook has run since it yielded, makes it look at the box:
//     one login that evicts nobody. A free box ends the pause and the read
//     is answered fresh; the owner still there renews the pause. A write
//     still takes the box back: a write must apply.
//
// So the two never fight: the owner at home keeps the box, the owner away
// gets the relay at once, and a paused relay is "paused", not "offline".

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

// DefaultHomeProof is how soon after an owner's command took the box back
// the owner's session must take it again for the relay to conclude the
// phone is at home (#168): the phone at home reads the box at least every
// half minute (the app, the watch service), and the relay meets it on its
// next round. The owner away cannot take the box at all.
const DefaultHomeProof = 2 * time.Minute

// DefaultHomeHold is how long the « owner at home » verdict of a ping-pong
// holds (#144 after #168). The app reads through the hub about every half
// minute and probes « at home » every 5 s, so since #143 a read that reaches
// the relay from home is a short miss, not a habit. A minute covers two of
// the app's reads and a dozen probes: a phone stuck reaching the relay from
// home costs its owner one eviction a minute at most, not one per read as a
// hold of half a minute would (#144's loop), and it leaves room for one
// non-evicting look (DefaultOwnerLook) inside the hold. The owner who leaves
// right after a ping-pong gets old data for at most that minute, then fresh
// data on their next read, instead of the ~5 min 30 the box keeps their
// session.
const DefaultHomeHold = time.Minute

// probeRoute is the one call a paused relay makes once its backoff has run
// out (#158, #168): is the box free? The filter's state is one login and one
// page on the box, against five requests for the device list, and it is a
// read every adapter the relay runs on serves. An adapter that does not
// (501) leaves the look to the round's first snapshot, as before.
const probeRoute = "/api/filter"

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
	// tookAt is when an owner's command last took the box back; homeAt is
	// when the owner's session took it again within DefaultHomeProof
	// (#168): the phone was at home, and for DefaultHomeHold the owner's
	// reads stop taking the box (homeLocked). Zero when there is no such
	// verdict, or the box was free since.
	tookAt time.Time
	homeAt time.Time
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
	if !y.tookAt.IsZero() && y.now().Sub(y.tookAt) < DefaultHomeProof && !y.homeLocked() {
		// The take-back is spent: only a new one can arm the verdict again,
		// not a later yield to a session the owner left open.
		y.homeAt, y.tookAt = y.now(), time.Time{}
		if y.log != nil {
			y.log.Infof("agent: %s took the box again right after the relay took it back: the owner is at home, their reads through the hub are answered from the last read", holder)
		}
	}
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

// takeBack runs an owner's command that came through the hub (#94, #168):
// the box is taken back whoever holds it, and the pause ends. The returned
// func ends the command.
func (y *Yield) takeBack(what string) (done func()) {
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.pausedLocked() && y.log != nil {
		y.log.Infof("agent: a %s from the owner came through the hub, the owner is away: taking the box back", what)
	}
	y.force++
	y.until, y.holder, y.announced = time.Time{}, "", false
	if y.now != nil {
		y.tookAt = y.now()
	}
	return func() {
		y.mu.Lock()
		y.force--
		y.mu.Unlock()
	}
}

// readTakesBack reports whether an owner's read through the hub takes the
// box back (#168): yes, unless the owner's phone showed it is at home less
// than DefaultHomeHold ago.
func (y *Yield) readTakesBack() bool {
	if y == nil {
		return true
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return !y.homeLocked()
}

// homeLocked reports whether the « owner at home » verdict still holds.
func (y *Yield) homeLocked() bool {
	return !y.homeAt.IsZero() && y.now != nil && y.now().Sub(y.homeAt) < DefaultHomeHold
}

// probeDue reports whether the relay should ask the box whether it is free:
// it paused for the owner, and the backoff has run out (#168).
func (y *Yield) probeDue() bool {
	if y == nil {
		return false
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.announced && y.force == 0 && y.now != nil && !y.pausedLocked()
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
	y.until, y.holder, y.announced, y.homeAt = time.Time{}, "", false, time.Time{}
}

// settled is called once the relay read the box again without meeting the
// owner: the owner's phone no longer shows it is at home (#168), and if a
// pause was announced, it says it is over (#158). It stays quiet
// while the owner is still there, whatever the number of looks.
func (y *Yield) settled() {
	if y == nil {
		return
	}
	y.mu.Lock()
	defer y.mu.Unlock()
	if y.pausedLocked() {
		return
	}
	y.homeAt = time.Time{} // the box is free: the owner is no longer on it
	if !y.announced {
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
