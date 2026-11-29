package domain

import "time"

// The reserved Wi-Fi (RFC-007 D9, #109) as the household's relay reports it
// on each heartbeat: « Réservé à la maison » (closed), « Ouvert avec mot de
// passe » (open), or « Ajout d'appareil » (window): an add window the owner
// signed whose networks the box still leaves open, its deadline passed or
// not. A relay in front of a box without the reserved Wi-Fi says nothing.
const (
	WiFiLockClosed = "closed"
	WiFiLockOpen   = "open"
	WiFiLockWindow = "window"
)

// LeftOpenAfter is how long after an add window's deadline, the box still
// open, the household is told « Votre Wi-Fi est resté ouvert » (D4).
const LeftOpenAfter = 10 * time.Minute

// WiFiLeftOpen reports whether a heartbeat says an add window is
// LeftOpenAfter past its deadline with the box still open, and that
// deadline: the household is told once per deadline.
func WiFiLeftOpen(rep Report, now time.Time) (time.Time, bool) {
	if rep.WiFiLock != WiFiLockWindow || rep.WiFiLockUntil.IsZero() {
		return time.Time{}, false
	}
	return rep.WiFiLockUntil, !now.Before(rep.WiFiLockUntil.Add(LeftOpenAfter))
}

// WiFiFoundOpen reports since when a heartbeat says the household's
// reserved Wi-Fi is found open outside Kergui (#132): the box's page, a
// phone at home. Only on a box it says open; the household is told once per
// such time.
func WiFiFoundOpen(rep Report) (time.Time, bool) {
	if rep.WiFiLock != WiFiLockOpen || rep.WiFiFoundOpen.IsZero() {
		return time.Time{}, false
	}
	return rep.WiFiFoundOpen, true
}

// WiFiLock is the household's reserved Wi-Fi as the lease holder last said
// it; the zero value is a relay that said nothing (no reserved Wi-Fi, or no
// relay).
type WiFiLock struct {
	State string
	Until time.Time
	// FoundOpen is since when it is found open outside Kergui (#132), zero
	// when not.
	FoundOpen time.Time
}

// OpenedOutside reports whether the household's reserved Wi-Fi is found
// open outside Kergui: WhatsApp « Le refermer » may then reach the relay,
// which checks its core finds it so.
func (w WiFiLock) OpenedOutside() bool {
	return w.State == WiFiLockOpen && !w.FoundOpen.IsZero()
}

// WindowRuns reports whether an add window runs at now: WhatsApp « OK » may
// then reach the relay, which checks it saw the device arrive.
func (w WiFiLock) WindowRuns(now time.Time) bool {
	return w.State == WiFiLockWindow && now.Before(w.Until)
}

// Reserved reports whether the household reserved its Wi-Fi to the house:
// an approval must then reach the box, which only the app or a running add
// window can do.
func (w WiFiLock) Reserved() bool {
	return w.State == WiFiLockClosed || w.State == WiFiLockWindow
}
