package trust

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// The add window of the closed Wi-Fi (RFC-007 D4, D9): « Ajout d'appareil :
// encore N min ». While the household's Wi-Fi is reserved to the house, an
// approval must reach the box, and the hub is not trusted to admit a device
// (RFC-005: it only transports). So the owner's phone signs the window it
// opened — which box, which networks, from when until when — in the relay
// policy, and signs it again for each « Encore 5 min ». The relay then
// accepts a hub-forwarded « OK » only for an address it saw arrive itself
// during that signed window, and closes the networks again at its deadline.
//
// That gives the hub no power it did not already have: during the window
// anyone with the password may join anyway.

// MaxWiFiWindow is the longest add window a relay honours: 5 minutes and two
// « Encore 5 min » (domain.WiFiWindowMax).
const MaxWiFiWindow = 15 * time.Minute

// Refusals of a hub-forwarded « OK » (the relay answers them signed).
var (
	// ErrNoWindow: the owner signed no add window.
	ErrNoWindow = errors.New("trust: no add window signed by the owner")
	// ErrWindowOver: the signed window has not started or is over.
	ErrWindowOver = errors.New("trust: the signed add window is not running")
	// ErrWindowBox: the window was signed for another box.
	ErrWindowBox = errors.New("trust: the signed add window is for another box")
	// ErrNotArrived: the device did not arrive during the signed window, as
	// far as this relay saw.
	ErrNotArrived = errors.New("trust: the relay did not see this device arrive during the add window")
)

// WiFiWindow is one add window, as the owner's phone opened it.
type WiFiWindow struct {
	// Box is the box's certificate pin, as the trust bundle names it.
	Box string `json:"box"`
	// APs are the networks the window opened, which the relay closes again
	// at the deadline.
	APs []string `json:"aps"`
	// Start is when the window opened; Until its deadline, extensions
	// included.
	Start time.Time `json:"start"`
	Until time.Time `json:"until"`
}

// Window returns the add window the owner signed, if it runs at now for box.
// A nil policy has none.
func (p *Policy) Window(box string, now time.Time) (WiFiWindow, error) {
	if p == nil || p.WiFiWindow == nil {
		return WiFiWindow{}, ErrNoWindow
	}
	w := *p.WiFiWindow
	if err := w.valid(); err != nil {
		return WiFiWindow{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(w.Box), strings.TrimSpace(box)) {
		return WiFiWindow{}, ErrWindowBox
	}
	if now.Before(w.Start) || !now.Before(w.Until) {
		return WiFiWindow{}, fmt.Errorf("%w: %s to %s", ErrWindowOver, w.Start.UTC().Format(time.RFC3339), w.Until.UTC().Format(time.RFC3339))
	}
	return w, nil
}

func (w WiFiWindow) valid() error {
	switch {
	case w.Start.IsZero() || w.Until.IsZero() || !w.Until.After(w.Start):
		return fmt.Errorf("%w: an add window needs a start before its deadline", ErrMalformed)
	case w.Until.Sub(w.Start) > MaxWiFiWindow:
		return fmt.Errorf("%w: an add window lasts %s at most", ErrMalformed, MaxWiFiWindow)
	}
	return nil
}

// SawArrive reports whether a device the relay first saw at arrivedAt
// arrived during the window. A zero time is a device never seen arrive.
func (w WiFiWindow) SawArrive(arrivedAt time.Time) bool {
	return !arrivedAt.IsZero() && !arrivedAt.Before(w.Start) && !arrivedAt.After(w.Until)
}

// IsApprovalPath reports whether path is /api/approvals/{mac}: the one
// approval the hub's narrow key may ask for.
func IsApprovalPath(path string) bool {
	_, ok := ApprovalTargetMAC(path)
	return ok
}

// ApprovalTargetMAC returns the MAC of /api/approvals/{mac}.
func ApprovalTargetMAC(path string) (string, bool) {
	parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/"), "/")
	if len(parts) != 3 || parts[0] != "api" || parts[1] != "approvals" || parts[2] == "" {
		return "", false
	}
	return parts[2], true
}
