package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// The reserved Wi-Fi through the relay (RFC-007 D9, #109): « Réservé à la
// maison », « Ouvert avec mot de passe », « Ajout d'appareil : encore N min ».
//
//   - The routes of the phone's core (GET /api/wifi/lock, POST
//     /api/wifi/lock/close|open|window) and PUT / DELETE /api/approvals/{mac}
//     are on the allow-list. The writes are refused as unverified until the
//     box model's wifi_lock_write is validated on hardware (#96).
//   - « Réserver à la maison » from away needs the relay in the allow list it
//     writes: the relay is always in it (this device, for the use case), as
//     long as it knows its own address on the box.
//   - The owner's phone signs the add window it opened (box, networks, start,
//     deadline) in the relay policy, and again for each « Encore 5 min ».
//     The relay closes those networks again at the deadline, and its
//     heartbeat says closed, open or window — the hub tells the household
//     when a window stayed open.
//   - WhatsApp « OK » during that window reaches the relay as PUT
//     /api/approvals/{mac} signed with the hub's narrow key. The relay runs
//     it only for a device it saw arrive itself during the signed window,
//     which gives the hub no power it did not have: anyone with the password
//     may join while the window runs.
//   - « 1 » (« Couper internet ») on a reserved Wi-Fi also takes the device
//     off the allow list (D5), never a relay nor a protected device (#106).
//   - The owner's phone signs the household's wish too (#132): reserved or
//     open, its networks, since when. The relay hands it to its core, which
//     keeps the later of its own and this one; the core's rounds then tell a
//     reserved Wi-Fi opened outside Kergui (the box's page, a phone at home),
//     and the heartbeat says since when, so the hub tells the household once:
//     « Le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ? ».
//   - WhatsApp « Le refermer » reaches the relay as POST /api/wifi/lock/close
//     signed with the hub's narrow key. The relay runs it only while its core
//     finds the reserved Wi-Fi open, and reserves it again itself (the
//     networks back to Allow, the box's rules kept): never the close the hub
//     sent.
//
// The relay's approvals are the box side only: the household's « Autorisé »
// itself is the hub's inventory (#58), which the hub or the co-owner's app
// writes. The relay never rebuilds the allow list from a list of its own:
// it adds or removes one address and keeps every other rule the box holds.

// RouteWiFiLock is the reserved Wi-Fi's state, and the prefix of its writes.
const RouteWiFiLock = "/api/wifi/lock"

// The adapter operations the routes use (domain.EndpointDoc.Operation).
const (
	opWiFiLock      = "wifi_lock"
	opWiFiLockWrite = "wifi_lock_write"
)

// The relay's own calls on the in-memory API, never on the allow-list
// (httpapi/wifilock.go).
const (
	routeLockAdmit    = RouteWiFiLock + "/admit"
	routeLockWithdraw = RouteWiFiLock + "/withdraw"
	routeLockReclose  = RouteWiFiLock + "/reclose"
	// routeLockAdopt hands the core the household's wish the owner signed,
	// routeLockReserveAgain is « Le refermer » from WhatsApp (#132).
	routeLockAdopt        = RouteWiFiLock + "/adopt"
	routeLockReserveAgain = RouteWiFiLock + "/reserve-again"
)

// The reserved Wi-Fi as the heartbeat says it.
const (
	LockClosed = "closed"
	LockOpen   = "open"
	LockWindow = "window"
)

// ErrRelayUnknown refuses « Réserver à la maison » through a relay that does
// not know its own address on the box: the reserved Wi-Fi would refuse it,
// and the household would lose its remote access.
var ErrRelayUnknown = errors.New("agent: this relay does not know its own address on the box, a reserved Wi-Fi would refuse it")

// ErrNotFoundOpen refuses WhatsApp « Le refermer » while the relay's core
// does not find the Wi-Fi the household reserved open outside Kergui (#132).
var ErrNotFoundOpen = errors.New("agent: the household's reserved Wi-Fi is not found open")

// lockState is what the relay knows of the reserved Wi-Fi. The loop and the
// commands run on the same goroutine, so it needs no lock.
type lockState struct {
	// state and until are what the heartbeat says (until: the window's
	// deadline, zero unless state is window); readAt is the last read.
	state  string
	until  time.Time
	readAt time.Time
	// reclosed is the deadline of the last signed window the relay closed
	// again (or found closed); refused the one whose re-close the
	// unverified box model refused, logged once.
	reclosed time.Time
	refused  time.Time
	// seen is when this relay first saw each address in its current stay on
	// the box, by normalised MAC; zero for the devices of its first look,
	// which it did not see arrive. looked: that first look happened.
	seen   map[string]time.Time
	looked bool
	// foundOpen is when the core found the reserved Wi-Fi opened outside
	// Kergui (RFC 3339, #132), "" when it is not.
	foundOpen string
	// wish is the household's wish last handed to the core, wished whether
	// one was.
	wish   trust.WiFiIntent
	wished bool
}

// noteSeen records the addresses of one device list: an address absent from
// the last list arrives now, one gone is forgotten.
func (a *Agent) noteSeen(macs []string) {
	now := a.now()
	next := make(map[string]time.Time, len(macs))
	for _, m := range macs {
		k := normMAC(m)
		if k == "" {
			continue
		}
		if at, ok := a.lock.seen[k]; ok {
			next[k] = at
		} else if a.lock.looked {
			next[k] = now
		} else {
			next[k] = time.Time{}
		}
	}
	a.lock.seen, a.lock.looked = next, true
}

func normMAC(s string) string {
	return strings.ToLower(strings.NewReplacer(":", "", "-", "", ".", "").Replace(strings.TrimSpace(s)))
}

// signedWindow is the add window the owner signed for this box, running or
// not, nil when there is none.
func (a *Agent) signedWindow() *trust.WiFiWindow {
	p := a.verifier.Policy()
	if p == nil || p.WiFiWindow == nil {
		return nil
	}
	w := *p.WiFiWindow
	if !strings.EqualFold(strings.TrimSpace(w.Box), strings.TrimSpace(a.boxPin())) {
		return nil
	}
	return &w
}

// boxPin is the box the owner signed the bundle for.
func (a *Agent) boxPin() string {
	if b := a.verifier.Bundle(); b != nil {
		return b.Network.RouterPin
	}
	return ""
}

// guardHubApproval is WhatsApp « OK » on a reserved Wi-Fi: the owner signed
// an add window for this box that runs now, and this relay saw the device
// arrive during it. The device list is read fresh: a hub that held the
// « OK » back must not be helped by a stale one.
func (a *Agent) guardHubApproval(ctx context.Context, mac string) (trust.WiFiWindow, error) {
	w, err := a.verifier.Policy().Window(a.boxPin(), a.now())
	if err != nil {
		return w, err
	}
	if _, err := a.deviceMACs(ctx); err != nil {
		return w, fmt.Errorf("%w: %v", ErrNotPresent, err)
	}
	if at, ok := a.lock.seen[normMAC(mac)]; !ok || !w.SawArrive(at) {
		return w, fmt.Errorf("%w: %s", trust.ErrNotArrived, mac)
	}
	return w, nil
}

// approvalRefusalCode is the code of a refused « OK », for the hub's answer.
func approvalRefusalCode(err error) string {
	switch {
	case errors.Is(err, trust.ErrNoWindow):
		return "no_window"
	case errors.Is(err, trust.ErrWindowOver):
		return "window_over"
	case errors.Is(err, trust.ErrWindowBox):
		return "window_box"
	case errors.Is(err, trust.ErrNotArrived):
		return "not_arrived"
	case errors.Is(err, ErrNotPresent):
		return "not_present"
	}
	return "window_invalid"
}

// isPreview is the close's preview (« Voici ce qui serait réservé »): it
// writes nothing, so it runs on an unverified box model.
func isPreview(rt route, body []byte) bool {
	if rt.kind != kindLockClose || len(body) == 0 {
		return false
	}
	var req struct {
		Preview bool `json:"preview"`
	}
	return json.Unmarshal(body, &req) == nil && req.Preview
}

// guardRelayKnown is « le relais de la maison est autorisé » (D9): the use
// case puts this device in the allow list, which it can only when the relay
// finds itself on the box.
func (a *Agent) guardRelayKnown(ctx context.Context) error {
	own, err := a.ownDeviceMAC(ctx)
	if err != nil || own == "" {
		return ErrRelayUnknown
	}
	return nil
}

// approval runs PUT / DELETE /api/approvals/{mac} on the box side: one
// address added to the allow list (on aps, the signed window's networks, or
// on the networks the box keeps reserved), or taken off it.
func (a *Agent) approval(ctx context.Context, method, raw string, aps []string) (int, []byte) {
	m, err := domain.ParseMAC(raw)
	if err != nil {
		return http.StatusBadRequest, refusal(err)
	}
	mac := m.String()
	if method == http.MethodPut {
		body, _ := json.Marshal(map[string]any{"mac": mac, "aps": aps})
		return a.call(ctx, http.MethodPost, routeLockAdmit, body)
	}
	if b := a.verifier.Bundle(); b != nil && b.IsProtected(mac) {
		return http.StatusForbidden, refusal(fmt.Errorf("%w: %s", ErrProtected, mac))
	}
	if own, _ := a.ownDeviceMAC(ctx); own != "" && sameMAC(own, mac) {
		return http.StatusForbidden, refusal(fmt.Errorf("%w: %s carries this relay", ErrSelfHarm, mac))
	}
	body, _ := json.Marshal(map[string]string{"mac": mac})
	return a.call(ctx, http.MethodPost, routeLockWithdraw, body)
}

// dropFromAllowList is the second half of a block on a reserved Wi-Fi (D5):
// the device leaves the allow list. Never the relay, another relay or a
// protected device (#106); nothing on an unverified box model, where the
// block alone (« Couper internet ») stands.
func (a *Agent) dropFromAllowList(ctx context.Context, mac string) {
	if b := a.verifier.Bundle(); b != nil && b.IsProtected(mac) {
		return
	}
	if own, _ := a.ownDeviceMAC(ctx); own != "" && sameMAC(own, mac) {
		return
	}
	if st := a.readLock(ctx); st != LockClosed && st != LockWindow {
		return
	}
	if err := a.requireVerified(ctx, opWiFiLockWrite); err != nil {
		a.log.Infof("agent: %s blocked, kept in the reserved Wi-Fi's list until the box model's writes are validated (%v)", mac, err)
		return
	}
	body, _ := json.Marshal(map[string]string{"mac": mac})
	if status, out := a.call(ctx, http.MethodPost, routeLockWithdraw, body); status >= 300 {
		a.log.Warnf("agent: %s blocked, but not taken off the reserved Wi-Fi's list: %d %s", mac, status, out)
	}
}

// maybeWiFiLock is the reserved Wi-Fi's part of a round: the signed window
// closed again at its deadline, and the state read for the heartbeat, at the
// snapshots' pace. Nothing while paused for the owner.
func (a *Agent) maybeWiFiLock(ctx context.Context) {
	if paused, _ := a.yield.Paused(); paused {
		return // a round's read just met the owner on the box (#168)
	}
	a.adoptWish(ctx)
	w := a.signedWindow()
	if w != nil && !a.now().Before(w.Until) && !a.lock.reclosed.Equal(w.Until) {
		a.recloseWindow(ctx, *w)
	}
	if !a.lock.readAt.IsZero() && a.now().Sub(a.lock.readAt) < a.timings.SnapshotEvery {
		return
	}
	a.readLock(ctx)
}

// adoptWish hands the core the household's wish the owner signed for this
// box (#132), once per wish. The core keeps the later of its own and this
// one, and writes nothing on the box. A core without the reserved Wi-Fi
// (`kergui serve` before #142) answers 501: the wish is not handed again.
func (a *Agent) adoptWish(ctx context.Context) {
	w, ok := a.verifier.Policy().Intent(a.boxPin())
	if !ok || a.lock.wished && sameWish(a.lock.wish, w) {
		return
	}
	wish := map[string]any{"reserved": w.Reserved, "household_aps": w.HouseholdAPs,
		"visitor_aps": w.VisitorAPs, "visitors_closed": w.VisitorsClosed, "since": w.Since.UTC().Format(time.RFC3339)}
	if w.Networks != nil {
		wish["networks"] = w.Networks // the networks ticked (#167)
	}
	body, _ := json.Marshal(wish)
	status, out := a.call(ctx, http.MethodPost, routeLockAdopt, body)
	switch {
	case status == http.StatusNotImplemented:
		a.log.Infof("agent: this relay cannot watch the reserved Wi-Fi: an opening outside Kergui is not told from here")
	case status >= 300:
		a.log.Warnf("agent: the household's wish for the Wi-Fi was not taken: %d %s", status, out)
		return
	}
	a.lock.wish, a.lock.wished = w, true
	a.lock.readAt = time.Time{} // read the box again with the new wish
}

func sameWish(a, b trust.WiFiIntent) bool {
	return a.Box == b.Box && a.Reserved == b.Reserved && a.VisitorsClosed == b.VisitorsClosed && a.Since.Equal(b.Since) &&
		slices.Equal(a.HouseholdAPs, b.HouseholdAPs) && slices.Equal(a.VisitorAPs, b.VisitorAPs) &&
		slices.Equal(a.Networks, b.Networks)
}

// guardHubReserve is WhatsApp « Le refermer » (#132): the relay's core finds
// the Wi-Fi the household reserved open outside Kergui, read fresh.
func (a *Agent) guardHubReserve(ctx context.Context) error {
	if a.readLock(ctx); a.lock.foundOpen == "" {
		return ErrNotFoundOpen
	}
	return nil
}

// reserveAgain runs « Le refermer » on the core: the networks the household
// reserved back to Allow, the box's rules kept. The hub's body is not read.
func (a *Agent) reserveAgain(ctx context.Context) (int, []byte) {
	status, body := a.call(ctx, http.MethodPost, routeLockReserveAgain, nil)
	a.lock.readAt = time.Time{}
	if status >= 300 {
		return status, body
	}
	var out struct {
		Reserved bool `json:"reserved"`
	}
	if json.Unmarshal(body, &out) == nil && !out.Reserved {
		return http.StatusConflict, refusalCode(ErrNotFoundOpen, "not_found_open")
	}
	a.log.Infof("agent: « Le refermer » from WhatsApp: the Wi-Fi is reserved to the house again")
	return status, body
}

// recloseWindow closes the networks of the signed window again, once.
func (a *Agent) recloseWindow(ctx context.Context, w trust.WiFiWindow) {
	if a.readLock(ctx) == LockClosed {
		a.lock.reclosed = w.Until // « Refermer maintenant » came first
		return
	}
	if a.lock.state == "" {
		return // a box without the reserved Wi-Fi, or unreadable now
	}
	if err := a.requireVerified(ctx, opWiFiLockWrite); err != nil {
		if !a.lock.refused.Equal(w.Until) {
			a.lock.refused = w.Until
			a.log.Warnf("agent: the add window is over, but the box model's writes are not validated: the Wi-Fi stays open (%v)", err)
		}
		return
	}
	body, _ := json.Marshal(map[string]any{"aps": w.APs})
	status, out := a.call(ctx, http.MethodPost, routeLockReclose, body)
	if status >= 300 {
		a.log.Warnf("agent: the add window is over, the Wi-Fi could not be reserved again: %d %s", status, out)
		return
	}
	a.lock.reclosed = w.Until
	a.lock.state, a.lock.until, a.lock.readAt = LockClosed, time.Time{}, a.now()
	a.log.Infof("agent: add window over, the Wi-Fi is reserved to the house again")
}

// readLock reads the reserved Wi-Fi's state and returns it: closed, open,
// window, or "" on a box without it.
func (a *Agent) readLock(ctx context.Context) string {
	a.lock.readAt = a.now()
	body, err := a.read(ctx, RouteWiFiLock)
	return a.noteLock(body, err)
}

// noteLock keeps what a read of the reserved Wi-Fi said, for the heartbeat
// and the watch, and returns its state.
func (a *Agent) noteLock(body []byte, err error) string {
	if err != nil {
		if !errors.Is(err, errNotImplemented) {
			a.log.Warnf("agent: reading the reserved Wi-Fi: %v", err)
		}
		a.lock.state, a.lock.until, a.lock.foundOpen = "", time.Time{}, ""
		return ""
	}
	var st struct {
		State  string `json:"state"`
		Window struct {
			Until string `json:"until"`
		} `json:"window"`
		FoundOpen      bool   `json:"found_open"`
		FoundOpenSince string `json:"found_open_since"`
	}
	a.lock.foundOpen = ""
	if err := json.Unmarshal(body, &st); err != nil {
		a.lock.state, a.lock.until = "", time.Time{}
		return ""
	}
	a.lock.state, a.lock.until = LockOpen, time.Time{}
	if st.State == LockOpen && st.FoundOpen {
		a.lock.foundOpen = st.FoundOpenSince
		if _, err := time.Parse(time.RFC3339, st.FoundOpenSince); err != nil {
			a.lock.foundOpen = a.now().UTC().Format(time.RFC3339)
		}
	}
	switch st.State {
	case LockClosed:
		a.lock.state = LockClosed
	case LockWindow:
		a.lock.state = LockWindow
		a.lock.until, _ = time.Parse(time.RFC3339, st.Window.Until)
		if w := a.signedWindow(); a.lock.until.IsZero() && w != nil {
			a.lock.until = w.Until
		}
	case LockOpen, "busy":
		// The box leaves the networks open: an add window the owner signed
		// and the relay has not closed again yet, its deadline passed or
		// not, or the household's choice.
		if w := a.signedWindow(); w != nil && !a.lock.reclosed.Equal(w.Until) {
			a.lock.state, a.lock.until, a.lock.foundOpen = LockWindow, w.Until, ""
		}
	default:
		a.lock.state = ""
	}
	return a.lock.state
}

// lockReport is the heartbeat's state, deadline, and since when the
// reserved Wi-Fi is found open outside Kergui.
func (a *Agent) lockReport() (state, until, foundOpen string) {
	if a.lock.state == LockWindow && !a.lock.until.IsZero() {
		return a.lock.state, a.lock.until.UTC().Format(time.RFC3339), ""
	}
	return a.lock.state, "", a.lock.foundOpen
}
