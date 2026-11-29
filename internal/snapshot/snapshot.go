// Package snapshot is the wire contract of the state a relay pushes to the
// hub on its own: what kinds there are, and what each body looks like.
//
// It sits apart from both sides on purpose. The relay (internal/agent) signs
// these bytes and the hub (internal/hub/inventory) reads them, and neither
// should own the other's format. The signature covers the exact bytes that
// travelled (trust.Signed), so a field added here never invalidates a
// snapshot signed by an older relay.
package snapshot

import (
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// The kinds a relay pushes. RFC-005 sets the cadence: devices every 60 s,
// observations every 15 s (#140), SSIDs every 5 min; the reserved Wi-Fi and
// the Wi-Fi deny list every 60 s, the consumption every 2 min (#151).
const (
	// KindDevices is the device list the app opens on. Its body is the
	// /api/devices JSON as it is, because H1 already serves it to the app
	// unchanged.
	KindDevices = "devices"
	// KindObservations is everything one poll says about each station. It is
	// what the hub's inventory diff and device recognition work on.
	KindObservations = "observations"
	// KindSSIDs is the household's Wi-Fi networks.
	KindSSIDs = "ssids"
	// KindWiFiLock is the reserved Wi-Fi (RFC-007): its state, the add
	// window, the lists. The body is the /api/wifi/lock JSON as it is (#151).
	KindWiFiLock = "wifi_lock"
	// KindWiFiBlocked is the box's Wi-Fi deny list, the /api/wifi/blocked
	// JSON as it is (#151).
	KindWiFiBlocked = "wifi_blocked"
	// KindUsage is this month's consumption per device, with its days: the
	// /api/usage JSON as it is, which the app merges with its own (#149,
	// #151).
	KindUsage = "usage"
)

// The kinds the app opens a screen on (#151): the device list, the Wi-Fi
// networks, the reserved Wi-Fi, the Wi-Fi deny list and the consumption.
// A kind the box cannot serve (its adapter answers 501) is pushed with an
// empty body, so the app says so at once instead of asking the box.
// The observations are the hub's own input and are not served.

// MaxBytes bounds one signed snapshot as the hub stores it. A month of
// consumption with its days for a hundred devices is about 250 KiB.
const MaxBytes = 512 << 10

// Stored reports whether the hub keeps a snapshot of this kind. It keeps one
// per kind and per household; a kind it does not know (a newer relay's) is
// accepted and dropped, so the table stays bounded.
func Stored(kind string) bool {
	switch kind {
	case KindDevices, KindObservations, KindSSIDs, KindWiFiLock, KindWiFiBlocked, KindUsage:
		return true
	}
	return false
}

// Served reports whether the app may read the last snapshot of this kind
// from the hub (GET router/snapshots/{kind}).
func Served(kind string) bool {
	return kind != KindObservations && Stored(kind)
}

// Observations is the body of an observations snapshot.
type Observations struct {
	// RelayMAC is the MAC of the device carrying the relay, when it could
	// work it out (it matches its own LAN IP in the device list). The hub
	// keeps it out of the alerts and refuses to let the WhatsApp key block
	// it: cutting the relay would end the household's remote access.
	RelayMAC string `json:"relay_mac,omitempty"`
	// Degraded says the relay could not read the full per-station view and
	// derived these observations from the device list instead. The hub still
	// uses them, but it knows they carry no lease and no radio.
	Degraded bool                   `json:"degraded,omitempty"`
	Hosts    []port.ObservationView `json:"hosts"`
	// Names are the household's names for its devices, by MAC, as the relay
	// keeps them (#95): what the owner called each one, only those that have
	// a name. The hub calls a device by that name in its alerts instead of a
	// guess from the host name (#141). A relay of #141 always sends the
	// field, empty when nobody named anything; one older than that sends
	// none, and the hub keeps the names it had.
	Names map[string]string `json:"names"`
}

// SSIDs is the body of an SSID snapshot. Passwords are never in it: the
// router's own are not read back to anyone (core rule C5).
type SSIDs struct {
	RelayMAC string            `json:"relay_mac,omitempty"`
	SSIDs    []domain.WiFiSSID `json:"ssids"`
}
