package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/entitlement"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase"
)

// The closed Wi-Fi (RFC-007 D4, D8, #107): the routes the phone's core serves
// and, with the same paths, the relay (#109).
//
//	GET  /api/wifi/lock          the box's state, the intent, the places, the window
//	POST /api/wifi/lock/close    {"preview", "visitor_aps", "visitors_closed", "allow", "networks"}: Max, the preview free;
//	                             allow: {"<ap>": ["<mac>", …]}, the devices of each network (#160);
//	                             networks: ["<ap>", …], the networks ticked, the others never written (#167)
//	POST /api/wifi/lock/open     free, even with a lapsed pass
//	POST /api/wifi/lock/window   {"action": "open" | "extend" | "close"}: open and extend Max
//
// The relay's own calls (internal/agent/wifilock.go), which it makes on the
// box side of what the household signed, and which are not on its allow-list:
//
//	POST /api/wifi/lock/admit     {"mac", "aps"}: one address added (« OK » in a window, a co-owner away)
//	POST /api/wifi/lock/withdraw  {"mac"}: one address taken off (« 1 » on a reserved Wi-Fi)
//	POST /api/wifi/lock/reclose   {"aps"}: the signed window's networks closed again at its deadline
//	POST /api/wifi/lock/adopt     {"reserved", "household_aps", "visitor_aps", "visitors_closed", "networks", "since"}:
//	                              the household's wish the owner signed, the later one wins (#132)
//	POST /api/wifi/lock/reserve-again  « Le refermer » from WhatsApp: a box found open, back to Allow (#132)
//
// « Refermer maintenant » (window "close") is not gated: it only does early
// what the deadline does anyway, for free, a few minutes later. Neither is the
// re-close at the deadline, which runs on every device listing (TickIfDue).

// wifiAPView is one access point as the box reports it.
type wifiAPView struct {
	ID       string `json:"id"`
	Band     string `json:"band"`
	Name     string `json:"name"`
	Mode     string `json:"mode"`
	Visitors bool   `json:"visitors"`
}

// wifiWindowView is the add window; until is "" when none runs.
type wifiWindowView struct {
	Until       string `json:"until"`
	MinutesLeft int    `json:"minutes_left"`
	CanExtend   bool   `json:"can_extend"`
}

type wifiLockStatusView struct {
	// State is what the button shows: open, closed, window, busy.
	State          string         `json:"state"`
	APs            []wifiAPView   `json:"aps"`
	HouseholdAPs   []string       `json:"household_aps"`
	VisitorAPs     []string       `json:"visitor_aps"`
	VisitorsClosed bool           `json:"visitors_closed"`
	Window         wifiWindowView `json:"window"`
	Allowed        int            `json:"allowed"`
	Places         int            `json:"places"`
	PlacesKnown    bool           `json:"places_known"`
	// FoundOpen: reserved by the household, found open outside Kergui
	// (#132), since FoundOpenSince: the app asks « Le refermer ? ».
	FoundOpen      bool   `json:"found_open"`
	FoundOpenSince string `json:"found_open_since"`
	// Intended: the household closed its Wi-Fi (the stored intent).
	Intended bool     `json:"intended"`
	Since    string   `json:"since"`
	Cut      []string `json:"cut"`
	// Lists are the devices the household chose for each reserved network
	// (#160), by access point; null when it never chose.
	Lists map[string][]string `json:"lists"`
	// Networks are the networks the reservation covers (#167).
	Networks []string `json:"networks"`
}

type wifiLockFullView struct {
	Kind  string `json:"kind"`
	Limit int    `json:"limit"`
	Used  int    `json:"used"`
}

type wifiLockPreviewView struct {
	HouseholdAPs   []string `json:"household_aps"`
	VisitorAPs     []string `json:"visitor_aps"`
	ClosedAPs      []string `json:"closed_aps"`
	VisitorsClosed bool     `json:"visitors_closed"`
	// Networks are the ones of closed_aps the reservation writes (#167).
	Networks []string `json:"networks"`
	Devices  []string `json:"devices"`
	Always   []string `json:"always"`
	// Relays are the relays whose address is known; none while the
	// household has one is « relais inconnu ».
	Relays      []string          `json:"relays"`
	Self        string            `json:"self"`
	SelfPrivate bool              `json:"self_private"`
	Places      int               `json:"places"`
	PlacesKnown bool              `json:"places_known"`
	Full        *wifiLockFullView `json:"full"`
	// Closed: the box was closed (false for a preview).
	Closed bool `json:"closed"`
	// Network by network (#160): what each closed network gets (lists),
	// whether that is the household's own choice (per_network), the devices
	// offered (candidates), the ones seen on each network and the ones
	// checked by default, the free rules of the shared table (slots) and how
	// many the reservation writes (rules).
	Lists      map[string][]string `json:"lists"`
	PerNetwork bool                `json:"per_network"`
	Candidates []string            `json:"candidates"`
	Seen       map[string][]string `json:"seen"`
	Suggested  map[string][]string `json:"suggested"`
	Slots      int                 `json:"slots"`
	SlotsKnown bool                `json:"slots_known"`
	Rules      int                 `json:"rules"`
}

// macLists is lists by access point, as JSON; nil stays nil.
func macLists(lists map[string][]domain.MAC) map[string][]string {
	if lists == nil {
		return nil
	}
	out := make(map[string][]string, len(lists))
	for ap, l := range lists {
		out[ap] = macList(l)
	}
	return out
}

func macList(ms []domain.MAC) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		if !m.IsZero() {
			out = append(out, m.String())
		}
	}
	return out
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func windowView(w usecase.WiFiWindow) wifiWindowView {
	return wifiWindowView{Until: stamp(w.Until), MinutesLeft: w.MinutesLeft, CanExtend: w.CanExtend}
}

func previewView(p usecase.WiFiLockPreview) wifiLockPreviewView {
	v := wifiLockPreviewView{
		HouseholdAPs: orEmpty(p.HouseholdAPs), VisitorAPs: orEmpty(p.VisitorAPs), ClosedAPs: orEmpty(p.ClosedAPs),
		Networks: orEmpty(p.Networks), VisitorsClosed: p.VisitorsClosed, Devices: macList(p.Devices), Always: macList(p.Always),
		Relays: macList(p.Relays), SelfPrivate: p.SelfPrivate, Places: p.Places, PlacesKnown: p.PlacesKnown,
	}
	if !p.Self.IsZero() {
		v.Self = p.Self.String()
	}
	if p.Full != nil {
		v.Full = &wifiLockFullView{Kind: p.Full.Kind, Limit: p.Full.Limit, Used: p.Full.Used}
	}
	v.Lists, v.PerNetwork, v.Candidates = macLists(p.Lists), p.PerNetwork, macList(p.Candidates)
	v.Seen, v.Suggested = macLists(p.Seen), macLists(p.Suggested)
	v.Slots, v.SlotsKnown, v.Rules = p.Slots, p.SlotsKnown, p.Rules
	return v
}

// decodeOptional reads an optional JSON body into v: an empty body keeps v.
func decodeOptional(w http.ResponseWriter, r *http.Request, v any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

func (s *Server) wifiLockStatus(w http.ResponseWriter, r *http.Request) {
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return
	}
	// The app back in the foreground reads this first: an add window past
	// its deadline is closed again before the button shows anything.
	s.wifiLockTick(r.Context())
	st, err := s.svc.WiFiLock.Status(r.Context(), s.filterInput())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	v := wifiLockStatusView{
		State: st.State, APs: []wifiAPView{}, HouseholdAPs: orEmpty(st.HouseholdAPs), VisitorAPs: orEmpty(st.VisitorAPs),
		VisitorsClosed: st.VisitorsClosed, Window: windowView(st.Window), Allowed: st.Allowed,
		Places: st.Places, PlacesKnown: st.PlacesKnown, FoundOpen: st.FoundOpen, FoundOpenSince: stamp(st.FoundOpenSince),
		Intended: st.Closed, Since: stamp(st.Since), Cut: macList(st.Cut), Lists: macLists(st.Lists),
		Networks: orEmpty(st.Networks),
	}
	for _, ap := range st.APs {
		v.APs = append(v.APs, wifiAPView{ID: ap.ID, Band: ap.Band, Name: ap.Name, Mode: ap.Mode, Visitors: ap.Visitors})
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) wifiLockClose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Preview bool `json:"preview"`
		// VisitorAPs: the household's answer to « Ce réseau est-il pour vos
		// visiteurs ? »; absent keeps the answer stored.
		VisitorAPs     []string `json:"visitor_aps"`
		VisitorsClosed bool     `json:"visitors_closed"`
		// Allow: the devices chosen for each network (#160), by access
		// point; absent keeps the lists kept, or every approved device.
		Allow map[string][]string `json:"allow"`
		// Networks: the networks ticked (#167); absent keeps the last ones,
		// or every one when the household never chose.
		Networks []string `json:"networks"`
	}
	if err := decodeOptional(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return
	}
	in := usecase.WiFiCloseInput{MACFilterInput: s.filterInput(), VisitorAPs: req.VisitorAPs, VisitorsClosed: req.VisitorsClosed,
		Networks: req.Networks}
	if req.Allow != nil {
		in.Allow = map[string][]domain.MAC{}
		for ap, raw := range req.Allow {
			in.Allow[ap] = []domain.MAC{}
			for _, m := range raw {
				mac, err := domain.ParseMAC(m)
				if err != nil {
					s.writeErr(w, err)
					return
				}
				in.Allow[ap] = append(in.Allow[ap], mac)
			}
		}
	}
	if req.Preview {
		p, err := s.svc.WiFiLock.Preview(r.Context(), in)
		if err != nil {
			s.writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, previewView(p))
		return
	}
	if !s.entitled(w, r, entitlement.FeatureWiFiLock) {
		return
	}
	p, err := s.svc.WiFiLock.Close(r.Context(), in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.changed()
	v := previewView(p)
	v.Closed = true
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) wifiLockOpen(w http.ResponseWriter, r *http.Request) {
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return
	}
	if !s.entitled(w, r, entitlement.FeatureWiFiUnlock) {
		return
	}
	res, err := s.svc.WiFiLock.Open(r.Context(), s.filterInput())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.changed()
	writeJSON(w, http.StatusOK, map[string]any{"open": true, "restoring": macList(res.Restoring)})
}

func (s *Server) wifiLockWindow(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if err := decodeOptional(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return
	}
	var (
		win usecase.WiFiWindow
		err error
	)
	switch req.Action {
	case "open", "extend":
		if !s.entitled(w, r, entitlement.FeatureWiFiLock) {
			return
		}
		if req.Action == "open" {
			win, err = s.svc.WiFiLock.OpenWindow(r.Context(), s.filterInput())
		} else {
			win, err = s.svc.WiFiLock.ExtendWindow(r.Context(), s.filterInput())
		}
	case "close":
		err = s.svc.WiFiLock.CloseWindow(r.Context(), s.filterInput())
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `action must be "open", "extend" or "close"`})
		return
	}
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.changed()
	writeJSON(w, http.StatusOK, map[string]any{"action": req.Action, "window": windowView(win)})
}

// wifiLockTick closes the Wi-Fi again once an add window is past its
// deadline. It never fails the call it runs in: its outcome is in the journal.
func (s *Server) wifiLockTick(ctx context.Context) {
	if s.svc.WiFiLock == nil {
		return
	}
	if _, err := s.svc.WiFiLock.TickIfDue(ctx, s.filterInput()); err != nil {
		s.svc.Logger.Warnf("Le Wi-Fi n'a pas pu être refermé pour l'instant : %v", err)
	}
}

// trustThroughLock is a block or an unblock while the closed Wi-Fi is
// involved (usecase.WiFiLock.Tracks, or « Le déconnecter aussi du Wi-Fi »
// asked): it goes through SetTrust, which writes the allow list too. False
// means the plain path.
func (s *Server) trustThroughLock(ctx context.Context, mac domain.MAC, cutWiFi bool) bool {
	if s.svc.WiFiLock == nil {
		return false
	}
	if cutWiFi {
		return true
	}
	on, err := s.svc.WiFiLock.Tracks(ctx, s.cfg.BaseURL, mac)
	if err != nil {
		s.svc.Logger.Warnf("état du Wi-Fi fermé illisible : %v", err)
	}
	return on
}

// relayLockRequest is the body of the relay's own calls.
type relayLockRequest struct {
	MAC string   `json:"mac"`
	APs []string `json:"aps"`
}

// relayLock decodes a relay call; false means it answered.
func (s *Server) relayLock(w http.ResponseWriter, r *http.Request, needMAC bool) (relayLockRequest, domain.MAC, bool) {
	var req relayLockRequest
	if err := decodeOptional(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return req, domain.MAC{}, false
	}
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return req, domain.MAC{}, false
	}
	if !needMAC {
		return req, domain.MAC{}, true
	}
	mac, err := domain.ParseMAC(req.MAC)
	if err != nil {
		s.writeErr(w, err)
		return req, domain.MAC{}, false
	}
	return req, mac, true
}

func (s *Server) wifiLockAdmit(w http.ResponseWriter, r *http.Request) {
	req, mac, ok := s.relayLock(w, r, true)
	if !ok {
		return
	}
	done, err := s.svc.WiFiLock.Admit(r.Context(), s.filterInput(), mac, req.APs)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if done {
		s.changed()
	}
	writeJSON(w, http.StatusOK, map[string]any{"mac": mac.String(), "admitted": done})
}

func (s *Server) wifiLockWithdraw(w http.ResponseWriter, r *http.Request) {
	_, mac, ok := s.relayLock(w, r, true)
	if !ok {
		return
	}
	done, err := s.svc.WiFiLock.Withdraw(r.Context(), s.filterInput(), mac)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if done {
		s.changed()
	}
	writeJSON(w, http.StatusOK, map[string]any{"mac": mac.String(), "withdrawn": done})
}

func (s *Server) wifiLockReclose(w http.ResponseWriter, r *http.Request) {
	req, _, ok := s.relayLock(w, r, false)
	if !ok {
		return
	}
	done, err := s.svc.WiFiLock.EndWindowOn(r.Context(), s.filterInput(), req.APs)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if done {
		s.changed()
	}
	writeJSON(w, http.StatusOK, map[string]any{"reclosed": done})
}

func (s *Server) wifiLockAdopt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Reserved       bool     `json:"reserved"`
		HouseholdAPs   []string `json:"household_aps"`
		VisitorAPs     []string `json:"visitor_aps"`
		VisitorsClosed bool     `json:"visitors_closed"`
		Networks       []string `json:"networks"`
		Since          string   `json:"since"`
	}
	if err := decodeOptional(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if s.svc.WiFiLock == nil {
		s.writeErr(w, domain.ErrNotImplemented)
		return
	}
	since, err := time.Parse(time.RFC3339, req.Since)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "since: not an RFC 3339 time"})
		return
	}
	changed, err := s.svc.WiFiLock.AdoptIntent(r.Context(), s.cfg.BaseURL, domain.WiFiLockIntent{
		Closed: req.Reserved, HouseholdAPs: req.HouseholdAPs, VisitorAPs: req.VisitorAPs,
		VisitorsClosed: req.VisitorsClosed, Networks: req.Networks, Since: since,
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"adopted": changed})
}

func (s *Server) wifiLockReserveAgain(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.relayLock(w, r, false); !ok {
		return
	}
	done, err := s.svc.WiFiLock.ReserveAgain(r.Context(), s.filterInput())
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if done {
		s.changed()
	}
	writeJSON(w, http.StatusOK, map[string]any{"reserved": done})
}
