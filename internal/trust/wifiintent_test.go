package trust

import (
	"errors"
	"testing"
	"time"
)

// The household's reservation in the relay policy (RFC-007 D9, #132): the
// owner's phone signs what it asked of the Wi-Fi, so the relay knows it was
// reserved and can tell a box opened outside Kergui; the hub's narrow key may
// then ask the relay to reserve it again, « Le refermer » on WhatsApp — and
// nothing else of the reserved Wi-Fi.

func TestPolicyIntent(t *testing.T) {
	reserved := &WiFiIntent{Box: windowBox, Reserved: true, HouseholdAPs: []string{"DEV.WIFI.AP1"}, Since: now}
	for _, c := range []struct {
		name string
		p    *Policy
		box  string
		ok   bool
	}{
		{"none signed", &Policy{}, windowBox, false},
		{"no policy", nil, windowBox, false},
		{"this box's", &Policy{WiFiIntent: reserved}, windowBox, true},
		{"this box's, in other case", &Policy{WiFiIntent: reserved}, "AB12CD34", true},
		{"another box's", &Policy{WiFiIntent: reserved}, "ffff", false},
		{"no time", &Policy{WiFiIntent: &WiFiIntent{Box: windowBox, Reserved: true}}, windowBox, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := c.p.Intent(c.box)
			if ok != c.ok || ok && (!got.Reserved || !got.Since.Equal(now)) {
				t.Fatalf("Intent = %+v, %v; want ok %v", got, ok, c.ok)
			}
		})
	}
}

// TestVerifyCommand_HubKeyMayAskToReserveAgain: « Le refermer » on WhatsApp
// is POST /api/wifi/lock/close under the narrow key, within its budget. The
// relay then checks its core found the reserved Wi-Fi open, and builds the
// close from the household's own choices, whatever the hub sent.
func TestVerifyCommand_HubKeyMayAskToReserveAgain(t *testing.T) {
	h := newHousehold(t)
	h.v.HubBlockLimit = 2
	if _, err := h.v.VerifyCommand(cmd(t, h.hub, "POST", PathWiFiLockClose), nil, now); err != nil {
		t.Fatalf("the hub key may not ask to reserve again: %v", err)
	}
	if _, err := h.v.VerifyCommand(cmd(t, h.hub, "POST", "/api/devices/ac:bb:cc:00:00:23/block"), nil, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.v.VerifyCommand(cmd(t, h.hub, "POST", PathWiFiLockClose), nil, now.Add(2*time.Second)); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("third = %v, want ErrRateLimited", err)
	}
	for _, c := range []struct{ method, path string }{
		{"PUT", PathWiFiLockClose},
		{"POST", PathWiFiLockClose + "/x"},
		{"POST", "/api/wifi/lock/open"},
	} {
		h := newHousehold(t)
		if _, err := h.v.VerifyCommand(cmd(t, h.hub, c.method, c.path), nil, now); !errors.Is(err, ErrScope) {
			t.Errorf("the hub key %s %s = %v, want ErrScope", c.method, c.path, err)
		}
	}
	if !IsReserveAgain("POST", PathWiFiLockClose) || IsReserveAgain("GET", PathWiFiLockClose) {
		t.Error("IsReserveAgain")
	}
}
