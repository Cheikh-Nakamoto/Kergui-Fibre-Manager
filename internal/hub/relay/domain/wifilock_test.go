package domain

import (
	"testing"
	"time"
)

// The reserved Wi-Fi as the lease holder's heartbeat says it (RFC-007 D9,
// #109): 10 minutes past an add window's deadline with the box still open,
// the household is told « Votre Wi-Fi est resté ouvert ».
func TestWiFiLeftOpen(t *testing.T) {
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name string
		rep  Report
		want bool
	}{
		{"10 min past the deadline", Report{WiFiLock: WiFiLockWindow, WiFiLockUntil: now.Add(-10 * time.Minute)}, true},
		{"an hour past it", Report{WiFiLock: WiFiLockWindow, WiFiLockUntil: now.Add(-time.Hour)}, true},
		{"9 min past it", Report{WiFiLock: WiFiLockWindow, WiFiLockUntil: now.Add(-9 * time.Minute)}, false},
		{"the window runs", Report{WiFiLock: WiFiLockWindow, WiFiLockUntil: now.Add(time.Minute)}, false},
		{"closed again", Report{WiFiLock: WiFiLockClosed}, false},
		{"open by choice", Report{WiFiLock: WiFiLockOpen}, false},
		{"a window with no deadline", Report{WiFiLock: WiFiLockWindow}, false},
		{"a relay that says nothing", Report{}, false},
	} {
		until, ok := WiFiLeftOpen(c.rep, now)
		if ok != c.want || (ok && !until.Equal(c.rep.WiFiLockUntil)) {
			t.Errorf("%s: WiFiLeftOpen = %v %v, want %v", c.name, until, ok, c.want)
		}
	}
}

func TestWiFiLockWindowRuns(t *testing.T) {
	now := time.Date(2026, 11, 28, 21, 0, 0, 0, time.UTC)
	if !(WiFiLock{State: WiFiLockWindow, Until: now.Add(time.Second)}).WindowRuns(now) {
		t.Error("a running window")
	}
	for _, w := range []WiFiLock{{State: WiFiLockWindow, Until: now}, {State: WiFiLockClosed}, {State: WiFiLockOpen}, {}} {
		if w.WindowRuns(now) {
			t.Errorf("%+v runs", w)
		}
	}
	if !(WiFiLock{State: WiFiLockClosed}).Reserved() || !(WiFiLock{State: WiFiLockWindow}).Reserved() ||
		(WiFiLock{State: WiFiLockOpen}).Reserved() || (WiFiLock{}).Reserved() {
		t.Error("Reserved")
	}
}
