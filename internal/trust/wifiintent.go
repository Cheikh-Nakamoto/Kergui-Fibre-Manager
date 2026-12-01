package trust

import (
	"strings"
	"time"
)

// The household's reserved Wi-Fi in the relay policy (RFC-007 D9, #132).
// The owner's phone signs what it last asked of the Wi-Fi — reserved to the
// house or open with the password, its networks, since when — so the relay's
// core keeps the same wish as the phone's (the later one wins, as for a
// backup, D10). The relay can then tell a box opened outside Kergui (the
// box's page, a phone at home) and the hub can tell the household, on
// WhatsApp: « Le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ? ».
//
// The hub's narrow key may answer « Le refermer » with one command, POST
// /api/wifi/lock/close. That gives the hub no power the owner did not sign:
// the relay runs it only while its core finds the Wi-Fi the household
// reserved open outside Kergui, and closes it again with the household's own
// choices, never with what the hub sent.

// WiFiIntent is the household's wish for its Wi-Fi, as the owner's phone
// last set it.
type WiFiIntent struct {
	// Box is the box's certificate pin, as the trust bundle names it.
	Box string `json:"box"`
	// Reserved: « Réservé à la maison »; false: « Ouvert avec mot de
	// passe ».
	Reserved bool `json:"reserved"`
	// HouseholdAPs, VisitorAPs and VisitorsClosed are the networks of each
	// kind and « Réserver aussi le Wi-Fi des visiteurs » (D2).
	HouseholdAPs   []string `json:"household_aps,omitempty"`
	VisitorAPs     []string `json:"visitor_aps,omitempty"`
	VisitorsClosed bool     `json:"visitors_closed,omitempty"`
	// Networks are the networks the household ticked to reserve (#167);
	// absent when it never chose (every one). The relay never reserves, nor
	// watches, a network left out.
	Networks []string `json:"networks,omitempty"`
	// Since is when the household last reserved or opened it.
	Since time.Time `json:"since"`
}

// PathWiFiLockClose is the reservation's route, the one the hub's narrow key
// may ask for « Le refermer ».
const PathWiFiLockClose = "/api/wifi/lock/close"

// Intent returns the household's wish the owner signed for box. A nil
// policy, another box's wish or one with no time has none.
func (p *Policy) Intent(box string) (WiFiIntent, bool) {
	if p == nil || p.WiFiIntent == nil || p.WiFiIntent.Since.IsZero() {
		return WiFiIntent{}, false
	}
	w := *p.WiFiIntent
	if !strings.EqualFold(strings.TrimSpace(w.Box), strings.TrimSpace(box)) {
		return WiFiIntent{}, false
	}
	return w, true
}

// IsReserveAgain reports whether a command is « Le refermer »: POST
// /api/wifi/lock/close.
func IsReserveAgain(method, path string) bool {
	return method == "POST" && strings.TrimSuffix(path, "/") == PathWiFiLockClose
}
