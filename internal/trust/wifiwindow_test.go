package trust

import (
	"errors"
	"testing"
	"time"
)

// The add window of the closed Wi-Fi (RFC-007 D9): the owner signs it in the
// relay policy, and the hub's narrow key may then ask the relay to authorise
// a device — only one the relay saw arrive itself during that window.

const windowBox = "ab12cd34"

func signedWindow(start, until time.Time) *WiFiWindow {
	return &WiFiWindow{Box: windowBox, APs: []string{"DEV.WIFI.AP1"}, Start: start, Until: until}
}

func TestPolicyWindow(t *testing.T) {
	start := now.Add(-2 * time.Minute)
	for _, c := range []struct {
		name string
		p    Policy
		box  string
		at   time.Time
		want error
	}{
		{"no window signed", Policy{}, windowBox, now, ErrNoWindow},
		{"a window that runs", Policy{WiFiWindow: signedWindow(start, now.Add(3*time.Minute))}, windowBox, now, nil},
		{"a window over", Policy{WiFiWindow: signedWindow(start, now.Add(-time.Second))}, windowBox, now, ErrWindowOver},
		{"at its deadline", Policy{WiFiWindow: signedWindow(start, now)}, windowBox, now, ErrWindowOver},
		{"not started yet", Policy{WiFiWindow: signedWindow(now.Add(time.Minute), now.Add(6*time.Minute))}, windowBox, now, ErrWindowOver},
		{"for another box", Policy{WiFiWindow: signedWindow(start, now.Add(3*time.Minute))}, "ffff", now, ErrWindowBox},
		{"longer than 15 min", Policy{WiFiWindow: signedWindow(now.Add(-20*time.Minute), now.Add(time.Minute))}, windowBox, now, ErrMalformed},
		{"no start", Policy{WiFiWindow: signedWindow(time.Time{}, now.Add(time.Minute))}, windowBox, now, ErrMalformed},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, err := c.p.Window(c.box, c.at)
			if !errors.Is(err, c.want) {
				t.Fatalf("Window = %v, want %v", err, c.want)
			}
			if c.want == nil && (w.Box != windowBox || !w.Until.Equal(c.p.WiFiWindow.Until)) {
				t.Errorf("Window returned %+v", w)
			}
		})
	}
	var nilPolicy *Policy
	if _, err := nilPolicy.Window(windowBox, now); !errors.Is(err, ErrNoWindow) {
		t.Errorf("no policy at all = %v, want ErrNoWindow", err)
	}
}

func TestWiFiWindowSawArrive(t *testing.T) {
	start, until := now.Add(-2*time.Minute), now.Add(3*time.Minute)
	w := *signedWindow(start, until)
	for _, c := range []struct {
		name string
		at   time.Time
		want bool
	}{
		{"arrived during the window", now, true},
		{"arrived as it opened", start, true},
		{"arrived before it", start.Add(-time.Second), false},
		{"arrived after it", until.Add(time.Second), false},
		{"never seen arrive", time.Time{}, false},
	} {
		if got := w.SawArrive(c.at); got != c.want {
			t.Errorf("%s: SawArrive = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestVerifyCommand_HubKeyMayAskToAuthorise: the narrow key may ask for one
// authorisation (« OK » during an add window); the relay then checks the
// window and the arrival. Nothing else about approvals is open to it.
func TestVerifyCommand_HubKeyMayAskToAuthorise(t *testing.T) {
	h := newHousehold(t)
	if _, err := h.v.VerifyCommand(cmd(t, h.hub, "PUT", "/api/approvals/ac:bb:cc:00:00:22"), nil, now); err != nil {
		t.Fatalf("the hub key may not ask to authorise: %v", err)
	}
	for _, c := range []struct{ method, path string }{
		{"DELETE", "/api/approvals/ac:bb:cc:00:00:22"},
		{"PUT", "/api/approvals"},
		{"PUT", "/api/approvals/ac:bb:cc:00:00:22/x"},
		{"POST", "/api/wifi/lock/window"},
		{"POST", "/api/wifi/lock/open"},
		{"GET", "/api/wifi/lock"},
	} {
		h := newHousehold(t)
		if _, err := h.v.VerifyCommand(cmd(t, h.hub, c.method, c.path), nil, now); !errors.Is(err, ErrScope) {
			t.Errorf("the hub key %s %s = %v, want ErrScope", c.method, c.path, err)
		}
	}
	if !IsApprovalPath("/api/approvals/ac:bb:cc:00:00:22") || IsApprovalPath("/api/approvals") {
		t.Error("IsApprovalPath")
	}
}

// TestVerifyCommand_HubAuthorisationsShareTheRateLimit: an authorisation
// spends the narrow key's budget like a block.
func TestVerifyCommand_HubAuthorisationsShareTheRateLimit(t *testing.T) {
	h := newHousehold(t)
	h.v.HubBlockLimit = 2
	for i, path := range []string{"/api/approvals/ac:bb:cc:00:00:22", "/api/devices/ac:bb:cc:00:00:23/block"} {
		if _, err := h.v.VerifyCommand(cmd(t, h.hub, map[int]string{0: "PUT", 1: "POST"}[i], path), nil, now); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
	if _, err := h.v.VerifyCommand(cmd(t, h.hub, "PUT", "/api/approvals/ac:bb:cc:00:00:24"), nil, now); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("third = %v, want ErrRateLimited", err)
	}
}
