package usecase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// WiFiLock is the closed Wi-Fi (RFC-007 D2, D4, D5): « Fermer mon Wi-Fi »,
// « Ouvrir mon Wi-Fi », the add window (« Ajouter un nouvel appareil »,
// « Encore 5 min », « Refermer maintenant ») and what Autoriser, À vérifier,
// Bloquer and Débloquer write on the box, open or closed.
//
// It owns the guarantees RFC-007 D7 gives the use case: this phone, the
// relays and the Owner phones are always in the allow list; the places are
// checked before any write; the add window's deadline is stored, and the
// next one to reach the box after it closes the Wi-Fi again; a box found
// open without a window is never closed by kergui: the household is told
// once per opening, and auto-reject runs meanwhile (#132). The adapter
// (port.WiFiAllowList) owns the box's ordering and the rollback.
//
// The approvals themselves (« Autorisé ») are kept by the host (#58): SetTrust
// writes the box side of a change and the « déconnecté du Wi-Fi » flag, and
// reads the approvals to build the allow list.
type WiFiLock struct {
	factory   port.RouterFactory
	vault     port.CredentialVault
	disco     port.DiscoveryPort
	store     port.WiFiLockRepository
	clock     port.Clock
	log       port.Logger
	self      port.SelfLocator      // nil: no device to spare
	approvals port.ApprovalReader   // nil: none kept here, the list is never built (ErrNoApprovals)
	household port.HouseholdDevices // nil: no relay, no Owner phone
	history   port.NetworkHistory   // nil: no device is known seen on a network
	purge     *PurgeStaleRules      // nil: a full list is reported as is
	spawn     func(func())

	mu        sync.Mutex
	restoring map[string]bool      // boxes whose refusals are being written back
	looked    map[string]time.Time // when TickIfDue last read each reserved box
	// noted serialises the « found open » bookkeeping, so that two rounds
	// at once tell the household once.
	noted sync.Mutex
}

// ErrNoApprovals refuses « Réserver à la maison » on a core that keeps none
// of the household's approvals (#58): a PC relay, `kergui serve` (#142). The
// list a reservation writes is built from them: it would hold this device
// alone and refuse every other device of the house. Such a core only adds
// or takes off one address, closes the window the owner signed again, and
// reserves the household's Wi-Fi again with the box's own rules
// (wifilock_relay.go).
var ErrNoApprovals = fmt.Errorf("%w: this Kergui keeps none of the household's approvals, "+
	"it does not build the reserved Wi-Fi's list: reserve it from the app", domain.ErrNotImplemented)

// WiFiLookEvery is how often the rounds read a reserved box, to see whether
// it was opened outside Kergui (#132).
const WiFiLookEvery = time.Minute

// The state the Wi-Fi button shows (RFC-007 D12), from what the box says.
const (
	WiFiStateOpen   = "open"   // « Wi-Fi ouvert »
	WiFiStateClosed = "closed" // « Wi-Fi fermé »
	WiFiStateWindow = "window" // « Wi-Fi ouvert pour N min »
	WiFiStateBusy   = "busy"   // « … En cours »
)

// NewWiFiLock wires the interactor.
func NewWiFiLock(f port.RouterFactory, v port.CredentialVault, d port.DiscoveryPort, store port.WiFiLockRepository,
	c port.Clock, l port.Logger) *WiFiLock {
	return &WiFiLock{factory: f, vault: v, disco: d, store: store, clock: c, log: l,
		spawn:     func(f func()) { go f() },
		restoring: map[string]bool{}, looked: map[string]time.Time{}}
}

// WithSelf finds the device running Kergui at the address self gives: it is
// always in the allow list and never cut (selfguard.go). It returns uc.
func (uc *WiFiLock) WithSelf(self port.SelfLocator) *WiFiLock { uc.self = self; return uc }

// WithApprovals reads « Autorisé » from a (RFC-007 D1). It returns uc.
func (uc *WiFiLock) WithApprovals(a port.ApprovalReader) *WiFiLock { uc.approvals = a; return uc }

// WithHousehold names the relays and the Owner phones, always in the allow
// list. It returns uc.
func (uc *WiFiLock) WithHousehold(h port.HouseholdDevices) *WiFiLock { uc.household = h; return uc }

// WithHistory reads on which networks each device was seen: the
// reservation checks them by default on those networks (#160). It returns uc.
func (uc *WiFiLock) WithHistory(h port.NetworkHistory) *WiFiLock { uc.history = h; return uc }

// WithPurge makes a block or a Wi-Fi refusal the box refuses because its
// list is full first purge the stale rules, then try once more (RFC-007 D6).
// It returns uc.
func (uc *WiFiLock) WithPurge(p *PurgeStaleRules) *WiFiLock { uc.purge = p; return uc }

// WithBackground runs the work Open leaves for later (the refusals written
// back) with run instead of a goroutine. It returns uc.
func (uc *WiFiLock) WithBackground(run func(func())) *WiFiLock { uc.spawn = run; return uc }

// lockSession is one logged-in look at the box: the gateway, the box's Wi-Fi
// access control, and the stored intent.
type lockSession struct {
	gw       port.RouterPort
	al       port.WiFiAllowList
	box      domain.WiFiLockBox
	intent   domain.WiFiLockIntent
	routerID string
	baseURL  string
}

func (uc *WiFiLock) session(ctx context.Context, in MACFilterInput) (*lockSession, error) {
	gw, err := loggedInGateway(ctx, uc.factory, uc.vault, uc.disco, routerTarget(in))
	if err != nil {
		return nil, err
	}
	al, ok := gw.(port.WiFiAllowList)
	if !ok {
		return nil, fmt.Errorf("%w: adapter %s cannot close the Wi-Fi", domain.ErrNotImplemented, gw.Meta().ID)
	}
	s := &lockSession{gw: gw, al: al, routerID: RouterID(in.BaseURL), baseURL: in.BaseURL}
	if s.box, err = al.WiFiLockBox(ctx); err != nil {
		return nil, err
	}
	if s.intent, err = uc.store.WiFiLockIntent(ctx, s.routerID); err != nil {
		return nil, err
	}
	return s, nil
}

// reread reads the box again after a write.
func (s *lockSession) reread(ctx context.Context) error {
	box, err := s.al.WiFiLockBox(ctx)
	if err == nil {
		s.box = box
	}
	return err
}

// lockAPs splits the enabled access points: the visitors' ones (the
// household's answer, D2, or the box's own mark), the household's (every
// other), and the ones a close shuts.
func lockAPs(box domain.WiFiLockBox, visitors []string, visitorsClosed bool) (household, guests, closed []string) {
	for _, ap := range box.APs {
		if ap.Visitors || slices.Contains(visitors, ap.ID) {
			guests = append(guests, ap.ID)
		} else {
			household = append(household, ap.ID)
		}
	}
	closed = append([]string(nil), household...)
	if visitorsClosed {
		closed = append(closed, guests...)
	}
	return household, guests, closed
}

// closedAPs are the access points the stored intent shuts, as the box has
// them; from the box when the household never closed (D2).
func (s *lockSession) closedAPs() []string {
	want := s.intent.ClosedAPs()
	if len(s.intent.HouseholdAPs) == 0 {
		_, _, want = lockAPs(s.box, s.intent.VisitorAPs, s.intent.VisitorsClosed)
	}
	out := make([]string, 0, len(want))
	for _, id := range want {
		if _, ok := s.box.AP(id); ok && (s.intent.Networks == nil || slices.Contains(s.intent.Networks, id)) {
			out = append(out, id)
		}
	}
	return out
}

// refusalAPs are the networks whose Wi-Fi refusals a reopening writes back
// (D4): the household's, only the ones it reserved when it chose (#167): a
// network it left out is not the reservation's to write.
func (s *lockSession) refusalAPs() []string {
	aps := s.householdAPs()
	if s.intent.Networks == nil {
		return aps
	}
	return slices.DeleteFunc(aps, func(ap string) bool { return !slices.Contains(s.intent.Networks, ap) })
}

// householdAPs are the household's access points, as the box has them.
func (s *lockSession) householdAPs() []string {
	want := s.intent.HouseholdAPs
	if len(want) == 0 {
		want, _, _ = lockAPs(s.box, s.intent.VisitorAPs, false)
	}
	out := make([]string, 0, len(want))
	for _, id := range want {
		if _, ok := s.box.AP(id); ok {
			out = append(out, id)
		}
	}
	return out
}

// inMode reports whether every one of aps is in mode (and there is one).
func (s *lockSession) inMode(aps []string, mode string) bool {
	for _, id := range aps {
		if ap, ok := s.box.AP(id); !ok || ap.Mode != mode {
			return false
		}
	}
	return len(aps) > 0
}

// boxClosed reports whether the box is closed as the household asked.
func (s *lockSession) boxClosed() bool { return s.inMode(s.closedAPs(), domain.WiFiModeAllow) }

// names are the broadcast names of aps, for the journal.
func (s *lockSession) names(aps []string) string {
	seen := map[string]bool{}
	var out []string
	for _, id := range aps {
		ap, _ := s.box.AP(id)
		n := apLabel(ap)
		if ap.ID == "" {
			n = id
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return strings.Join(out, ", ")
}

// members are who the allow list is built from: this phone, the relays and
// the Owner phones (always in it), the approvals, and the blocked devices
// (firewall rules and « déconnectés du Wi-Fi », never in it).
type members struct {
	self     domain.MAC
	relays   []domain.MAC
	owners   []domain.MAC
	always   macSet
	approved macSet
	blocked  macSet
	cut      macSet
	firewall macSet
}

func (uc *WiFiLock) members(ctx context.Context, s *lockSession) (members, error) {
	var m members
	me, ok, err := selfDevice(ctx, uc.self, s.gw, s.baseURL)
	if err != nil {
		return m, err
	}
	if ok {
		m.self = me.MAC
	}
	m.always = newMACSet([]domain.MAC{m.self})
	if uc.household != nil {
		relays, err := uc.household.RelayMACs(ctx, s.routerID)
		if err != nil {
			return m, fmt.Errorf("the household's relays: %w", err)
		}
		owners, err := uc.household.OwnerMACs(ctx, s.routerID)
		if err != nil {
			return m, fmt.Errorf("the Owner phones: %w", err)
		}
		m.relays, m.owners = relays, owners
		for _, l := range [][]domain.MAC{relays, owners} {
			for _, x := range l {
				m.always.add(x)
			}
		}
	}
	m.approved = macSet{}
	if uc.approvals != nil {
		approved, err := uc.approvals.ApprovedMACs(ctx, s.routerID)
		if err != nil {
			return m, fmt.Errorf("the approvals: %w", err)
		}
		m.approved = newMACSet(approved)
	}
	rules, err := s.gw.AccessRules(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotImplemented) {
		return m, err
	}
	m.firewall = macSet{}
	for _, r := range rules {
		if r.Mode == domain.AccessBlock {
			m.firewall.add(r.MAC)
		}
	}
	cut, err := uc.store.WiFiCutMACs(ctx, s.routerID)
	if err != nil {
		return m, err
	}
	m.cut = newMACSet(cut)
	m.blocked = newMACSet(m.firewall.list(), m.cut.list())
	return m, nil
}

// household is the domain's view of m.
func (m members) household() domain.WiFiHousehold {
	return domain.WiFiHousehold{Self: m.self, Relays: m.relays, Owners: m.owners,
		Approved: m.approved.list(), Blocked: m.blocked.list()}
}

// --- closing ----------------------------------------------------------------

// WiFiCloseInput is « Fermer mon Wi-Fi ».
type WiFiCloseInput struct {
	MACFilterInput
	// VisitorAPs are the networks the household says are for its visitors
	// (« Ce réseau est-il pour vos visiteurs ? », D2); nil keeps the answer
	// stored.
	VisitorAPs []string
	// VisitorsClosed: « Fermer aussi le Wi-Fi des visiteurs ».
	VisitorsClosed bool
	// Allow are the devices the household chose for each network (#160),
	// by access point id; this phone, the relays and the Owner phones are
	// added to each all the same. Nil: the lists kept from the last
	// reservation (« Le refermer »), or, when it never chose, every approved
	// device on every network, as before. Through the relay they are the
	// owner's, in the signed command: the relay never builds them (D9).
	Allow map[string][]domain.MAC
	// Networks are the networks the household ticked to reserve (#167),
	// among the ones a close shuts; a network left out is never written.
	// Nil: the ones it ticked last time (« Le refermer »), or every one
	// when it never chose, as before. Empty: none, refused.
	Networks []string
}

// WiFiLockPreview is what a close would write, read before any write
// (RFC-007 D4 step 1).
type WiFiLockPreview struct {
	HouseholdAPs, VisitorAPs, ClosedAPs []string
	VisitorsClosed                      bool
	// Networks are the ones of ClosedAPs the reservation writes (#167): the
	// household's ticks. The rules, the places and the lists are counted on
	// them; what the screen offers (Seen, Suggested) is for every one of
	// ClosedAPs, so it can tick another.
	Networks []string
	// Devices is the allow list; Always are the ones in it that cannot be
	// unchecked: this phone, the relays, the Owner phones.
	Devices, Always []domain.MAC
	// Relays are the household's relays the host knows the address of. None
	// while the household has one: the panel says « relais inconnu » (the
	// relay would be refused by the closed Wi-Fi).
	Relays []domain.MAC
	// Self is this phone, zero when it is not on the box (through the
	// relay). SelfPrivate: its address may change (D10, the advice line).
	Self        domain.MAC
	SelfPrivate bool
	// Places is how many devices the list can hold (D3), PlacesKnown false
	// when the model never said its limit.
	Places      int
	PlacesKnown bool
	// Full is « liste pleine », with the numbers, nil when it fits.
	Full *domain.AccessListFullError

	// Network by network (#160). Lists is what the reservation writes on
	// each closed network; PerNetwork, that they are the household's own
	// choice (Allow, or the kept lists) rather than every approved device.
	Lists      map[string][]domain.MAC
	PerNetwork bool
	// Candidates are the devices the screen offers on each network: the
	// approved ones not blocked, and the ones always in it. Seen are, per
	// network, the candidates seen on it; Suggested, the ones checked by
	// default: seen there, kept there by the last choice, or always in it.
	Candidates      []domain.MAC
	Seen, Suggested map[string][]domain.MAC
	// Slots are the rules the closed networks can hold between them (the
	// box's table is shared), SlotsKnown false when the limit is unknown;
	// Rules, how many the reservation writes: one per box checked.
	Slots      int
	SlotsKnown bool
	Rules      int
}

// Preview says what « Fermer mon Wi-Fi » would write. It writes nothing.
func (uc *WiFiLock) Preview(ctx context.Context, in WiFiCloseInput) (WiFiLockPreview, error) {
	s, err := uc.session(ctx, in.MACFilterInput)
	if err != nil {
		return WiFiLockPreview{}, err
	}
	p, _, _, err := uc.preview(ctx, s, in)
	return p, err
}

func (uc *WiFiLock) preview(ctx context.Context, s *lockSession, in WiFiCloseInput) (WiFiLockPreview, domain.WiFiLockTarget, members, error) {
	visitors := in.VisitorAPs
	if visitors == nil {
		visitors = s.intent.VisitorAPs
	}
	household, guests, offered := lockAPs(s.box, visitors, in.VisitorsClosed)
	p := WiFiLockPreview{HouseholdAPs: household, VisitorAPs: guests, ClosedAPs: offered, VisitorsClosed: in.VisitorsClosed}
	closed, err := chosenNetworks(offered, in.Networks, s.intent.Networks)
	if err != nil {
		return p, domain.WiFiLockTarget{}, members{}, err
	}
	p.Networks = closed
	lists := in.Allow
	if lists == nil {
		lists = s.intent.Lists // the household's last choice (« Le refermer »)
	}
	lists = onlyOn(lists, closed)
	if lists == nil && uc.approvals == nil {
		return p, domain.WiFiLockTarget{}, members{}, ErrNoApprovals
	}
	m, err := uc.members(ctx, s)
	if err != nil {
		return p, domain.WiFiLockTarget{}, m, err
	}
	var target domain.WiFiLockTarget
	if lists != nil {
		target, err = domain.HouseholdAllowLists(closed, domain.WiFiModeAllow, m.household(), lists)
	} else {
		target, err = domain.HouseholdAllowList(closed, domain.WiFiModeAllow, m.household())
	}
	if err != nil {
		return p, target, m, err
	}
	p.Devices, p.Always, p.Relays = target.Devices(), m.always.list(), newMACSet(m.relays).list()
	p.Self, p.SelfPrivate = m.self, !m.self.IsZero() && m.self.IsRandomized()
	p.Places, p.PlacesKnown = s.box.Places(closed)
	p.Slots, p.SlotsKnown = s.box.FreeSlots(closed)
	p.Rules, p.PerNetwork = target.RuleCount(), target.Lists != nil
	p.Lists = map[string][]domain.MAC{}
	for _, ap := range closed {
		p.Lists[ap] = target.On(ap)
	}
	uc.suggest(ctx, s, &p, m, offered)
	var full *domain.AccessListFullError
	if errors.As(s.box.CheckFits(target), &full) {
		p.Full = full
	}
	return p, target, m, nil
}

// errNoNetwork refuses a reservation with no network ticked.
var errNoNetwork = fmt.Errorf("%w: aucun réseau Wi-Fi de la maison à fermer", domain.ErrInvalidInput)

// chosenNetworks are the networks of offered a reservation writes (#167):
// the ones ticked (asked), or, when the request names none, the ones ticked
// last time (kept) still offered, or every one when it never chose.
func chosenNetworks(offered, asked, kept []string) ([]string, error) {
	pick := func(want []string) []string {
		out := []string{}
		for _, ap := range offered {
			if slices.Contains(want, ap) {
				out = append(out, ap)
			}
		}
		return out
	}
	var out []string
	switch {
	case asked != nil:
		out = pick(asked)
	case kept != nil:
		if out = pick(kept); len(out) == 0 {
			out = offered
		}
	default:
		out = offered
	}
	if len(out) == 0 {
		return nil, errNoNetwork
	}
	return out, nil
}

// onlyOn keeps the lists of the networks aps, nil when none is left.
func onlyOn(lists map[string][]domain.MAC, aps []string) map[string][]domain.MAC {
	if lists == nil {
		return nil
	}
	out := map[string][]domain.MAC{}
	for _, ap := range aps {
		if l, ok := lists[ap]; ok {
			out[ap] = l
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// suggest fills what the reservation screen offers on each closed network
// (#160): the candidates, the ones seen on it, and the ones checked by
// default (seen there, chosen there last time, or always in it).
func (uc *WiFiLock) suggest(ctx context.Context, s *lockSession, p *WiFiLockPreview, m members, closed []string) {
	cands := newMACSet(m.always.list())
	for _, mac := range m.approved.list() {
		if !m.blocked.has(mac) {
			cands.add(mac)
		}
	}
	for _, l := range p.Lists {
		for _, mac := range l {
			cands.add(mac)
		}
	}
	p.Candidates = cands.list()
	var seenOn map[string][]string
	if uc.history != nil {
		var err error
		if seenOn, err = uc.history.SeenNetworks(ctx, s.routerID); err != nil {
			uc.log.Warnf("Réseaux où chaque appareil a été vu illisibles : %v", err)
		}
	}
	p.Seen, p.Suggested = map[string][]domain.MAC{}, map[string][]domain.MAC{}
	for _, ap := range closed {
		info, _ := s.box.AP(ap)
		seen, checked := macSet{}, newMACSet(m.always.list())
		for _, mac := range p.Candidates {
			if info.Name != "" && slices.Contains(seenOn[mac.String()], info.Name) {
				seen.add(mac)
				checked.add(mac)
			}
		}
		for _, mac := range s.intent.Lists[ap] {
			if cands.has(mac) {
				checked.add(mac)
			}
		}
		p.Seen[ap], p.Suggested[ap] = seen.list(), checked.list()
	}
}

// clearLeftovers takes off the rules a reservation left on the box when it
// could neither finish nor be undone (#160): on each network it was writing,
// the devices it did not list before go, the mode left as the box has it. A
// network the box has in Allow since is left alone: someone reserved it.
func (uc *WiFiLock) clearLeftovers(ctx context.Context, s *lockSession) error {
	if len(s.intent.Pending) == 0 {
		return nil
	}
	byMode := map[string]*domain.WiFiLockTarget{}
	removed := 0
	for ap, before := range s.intent.Pending {
		info, ok := s.box.AP(ap)
		if !ok || info.Mode == domain.WiFiModeAllow {
			continue
		}
		was := newMACSet(before)
		var keep []domain.MAC
		for _, mac := range s.box.Rules[ap] {
			if was.has(mac) {
				keep = append(keep, mac)
			} else {
				removed++
			}
		}
		t := byMode[info.Mode]
		if t == nil {
			t = &domain.WiFiLockTarget{Mode: info.Mode, Lists: map[string][]domain.MAC{}}
			byMode[info.Mode] = t
		}
		t.APs = append(t.APs, ap)
		t.Lists[ap] = newMACSet(keep).list()
	}
	if removed > 0 {
		for _, mode := range slices.Sorted(maps.Keys(byMode)) {
			t := byMode[mode]
			slices.Sort(t.APs)
			if err := s.al.ApplyWiFiLock(ctx, *t); err != nil {
				uc.log.Warnf("Règles laissées par une réservation interrompue pas retirées : %v", err)
				return err
			}
		}
		if err := s.reread(ctx); err != nil {
			return err
		}
		uc.log.Infof("%d règle(s) laissée(s) sur la box par une réservation interrompue retirée(s)", removed)
	}
	s.intent.Pending = nil
	return uc.store.SaveWiFiLockIntent(context.WithoutCancel(ctx), s.routerID, s.intent)
}

// Close is « Fermer mon Wi-Fi » (RFC-007 D4): the preview, « liste pleine »
// before any write, the Wi-Fi refusals of the household's networks kept in
// kergui, then the box converged to Allow. A close the box refuses is undone
// by the adapter, and nothing is recorded as closed.
func (uc *WiFiLock) Close(ctx context.Context, in WiFiCloseInput) (WiFiLockPreview, error) {
	s, err := uc.session(ctx, in.MACFilterInput)
	if err != nil {
		return WiFiLockPreview{}, err
	}
	// A try that could not be undone left rules: they go first, and free
	// their room (#160).
	if err := uc.clearLeftovers(ctx, s); err != nil {
		return WiFiLockPreview{}, err
	}
	p, target, m, err := uc.preview(ctx, s, in)
	if err != nil {
		return p, err
	}
	if p.Full != nil {
		uc.log.Warnf("Wi-Fi pas fermé : la liste Wi-Fi est pleine (%d pour %d places)", p.Full.Used, p.Full.Limit)
		return p, p.Full
	}
	// The writes below outlive the caller's deadline (the adapter gives
	// them their own, #160): what is kept of them must too.
	keep := context.WithoutCancel(ctx)
	// D4 step 3: the refusals leave the box and stay recorded in kergui,
	// to be written back at the next open.
	kept := 0
	for _, mac := range banRefusals(s.box, p.Networks) {
		if m.always.has(mac) || m.cut.has(mac) {
			continue
		}
		if err := uc.store.SetWiFiCut(ctx, s.routerID, mac, true); err != nil {
			return p, err
		}
		kept++
	}
	if kept > 0 {
		uc.log.Infof("%d refus Wi-Fi gardé(s) dans Kergui, rétabli(s) à la prochaine ouverture", kept)
	}
	// What each network listed before, kept until the box says how it
	// ended: a try that can be neither finished nor undone is cleared from
	// it at the next one.
	pending := s.intent
	pending.Pending = map[string][]domain.MAC{}
	for _, ap := range target.APs {
		pending.Pending[ap] = append([]domain.MAC{}, s.box.Rules[ap]...)
	}
	if err := uc.store.SaveWiFiLockIntent(ctx, s.routerID, pending); err != nil {
		return p, err
	}
	if err := s.al.ApplyWiFiLock(ctx, target); err != nil {
		if errors.Is(err, domain.ErrWiFiLockNotUndone) {
			uc.log.Warnf("La réservation n'a pas pu se terminer, et la box n'a pas pu être remise comme avant : "+
				"les règles laissées seront retirées à la prochaine réservation (%v)", err)
			return p, err
		}
		pending.Pending = nil
		if serr := uc.store.SaveWiFiLockIntent(keep, s.routerID, pending); serr != nil {
			uc.log.Warnf("État de la réservation pas enregistré : %v", serr)
		}
		uc.log.Warnf("La réservation n'a pas pu se terminer, la box est remise comme avant : %v", err)
		return p, err
	}
	intent := domain.WiFiLockIntent{
		Closed: true, HouseholdAPs: p.HouseholdAPs, VisitorAPs: p.VisitorAPs, VisitorsClosed: p.VisitorsClosed,
		Since: uc.clock.Now(), Lists: target.Lists,
	}
	if in.Networks != nil || s.intent.Networks != nil {
		intent.Networks = p.Networks // the household's ticks (#167)
	}
	if err := uc.store.SaveWiFiLockIntent(keep, s.routerID, intent); err != nil {
		return p, err
	}
	uc.log.Infof("Wi-Fi fermé : %d appareil(s) autorisé(s) sur %s ; les autres en sont retirés dans moins d'une minute",
		len(p.Devices), s.names(p.Networks))
	return p, nil
}

// --- opening ----------------------------------------------------------------

// WiFiOpenResult is what « Ouvrir mon Wi-Fi » did.
type WiFiOpenResult struct {
	// Restoring are the devices « déconnectés du Wi-Fi » whose refusals are
	// being written back in the background (« … En cours »).
	Restoring []domain.MAC
}

// Open is « Ouvrir mon Wi-Fi », free (RFC-007 D4, D8): the household's
// networks go to Disabled at once, the allow list kept; the refusals of the
// devices « déconnectés du Wi-Fi » are written back afterwards, in the
// background (RestoreWiFiRefusals).
func (uc *WiFiLock) Open(ctx context.Context, in MACFilterInput) (WiFiOpenResult, error) {
	s, err := uc.session(ctx, in)
	if err != nil {
		return WiFiOpenResult{}, err
	}
	var toOpen []string
	for _, ap := range s.box.APs {
		// The networks the household left out of its reservation are not
		// the reopening's (#167).
		if ap.Mode == domain.WiFiModeAllow && (s.intent.Networks == nil || slices.Contains(s.intent.Networks, ap.ID)) {
			toOpen = append(toOpen, ap.ID)
		}
	}
	if len(toOpen) > 0 {
		if err := s.al.SetWiFiMode(ctx, toOpen, domain.WiFiModeDisabled); err != nil {
			uc.log.Warnf("Ouverture du Wi-Fi impossible : %v", err)
			return WiFiOpenResult{}, err
		}
	}
	intent := s.intent.EndWindow()
	intent.Closed, intent.Since, intent.FoundOpen = false, uc.clock.Now(), time.Time{}
	if err := uc.store.SaveWiFiLockIntent(ctx, s.routerID, intent); err != nil {
		return WiFiOpenResult{}, err
	}
	s.intent = intent
	uc.log.Infof("Wi-Fi ouvert : tout appareil qui a le mot de passe peut se connecter")

	m, err := uc.members(ctx, s)
	if err != nil {
		uc.log.Warnf("Refus Wi-Fi pas rétablis : %v", err)
		return WiFiOpenResult{}, nil
	}
	var res WiFiOpenResult
	for _, mac := range m.cut.list() {
		if !m.always.has(mac) {
			res.Restoring = append(res.Restoring, mac)
		}
	}
	if len(res.Restoring) == 0 {
		return res, nil
	}
	uc.setRestoring(s.routerID, true)
	bg := context.WithoutCancel(ctx)
	uc.spawn(func() {
		defer uc.setRestoring(s.routerID, false)
		if err := uc.RestoreWiFiRefusals(bg, in); err != nil {
			uc.log.Warnf("Refus Wi-Fi pas rétablis : %v", err)
		}
	})
	return res, nil
}

// RestoreWiFiRefusals is Open's second step (RFC-007 D4): on the household's
// networks, the allow rules go, the refusals of the devices « déconnectés du
// Wi-Fi » are written, and the networks go to Ban. Meanwhile those devices
// have no internet (their firewall rule). It does nothing once the Wi-Fi is
// closed again.
func (uc *WiFiLock) RestoreWiFiRefusals(ctx context.Context, in MACFilterInput) error {
	s, err := uc.session(ctx, in)
	if err != nil {
		return err
	}
	if s.intent.Closed {
		return nil
	}
	m, err := uc.members(ctx, s)
	if err != nil {
		return err
	}
	if len(m.cut) == 0 {
		return nil
	}
	if err := uc.writeRefusals(ctx, s, m, s.refusalAPs(), domain.MAC{}, domain.MAC{}); err != nil {
		return err
	}
	uc.log.Infof("Refus Wi-Fi rétablis pour %d appareil(s) déconnecté(s) du Wi-Fi", len(m.cut))
	return nil
}

// writeRefusals converges the networks aps of an open Wi-Fi to the
// devices « déconnectés du Wi-Fi » plus add, minus drop, plus the refusals
// the box already holds there (D5), through ApplyWiFiLock in Ban. A full
// table purges the stale refusals and tries again; the devices whose
// refusals the purge removed are no longer « déconnectés du Wi-Fi ».
func (uc *WiFiLock) writeRefusals(ctx context.Context, s *lockSession, m members, aps []string, add, drop domain.MAC) error {
	spare := m.always.list()
	deny := func(box domain.WiFiLockBox) []domain.MAC {
		cut, err := uc.store.WiFiCutMACs(ctx, s.routerID)
		if err != nil {
			cut = m.cut.list()
		}
		set := newMACSet(cut, banRefusals(box, aps), []domain.MAC{add})
		set.drop(drop)
		return set.list()
	}
	forgotten := func(macs []domain.MAC) {
		for _, mac := range macs {
			if err := uc.store.SetWiFiCut(ctx, s.routerID, mac, false); err != nil {
				uc.log.Warnf("« déconnecté du Wi-Fi » de %s pas oublié : %v", mac, err)
			}
		}
	}
	mac := add
	if mac.IsZero() {
		mac = drop
	}
	return refuseWithPurge(ctx, s.gw, s.baseURL, mac, uc.purge, uc.log, forgotten, func() error {
		return applyWiFiRefusals(ctx, s.al, aps, deny, spare)
	})
}

// --- the add window ---------------------------------------------------------

// WiFiWindow is the add window as the panel shows it.
type WiFiWindow struct {
	// Until is the deadline, zero when no window runs.
	Until time.Time
	// MinutesLeft, rounded up (« Wi-Fi ouvert pour 3 min »).
	MinutesLeft int
	// CanExtend: « Encore 5 min » adds something.
	CanExtend bool
}

func (uc *WiFiLock) window(i domain.WiFiLockIntent) WiFiWindow {
	now := uc.clock.Now()
	if !i.WindowOpen(now) {
		return WiFiWindow{}
	}
	return WiFiWindow{Until: i.WindowUntil, MinutesLeft: i.MinutesLeft(now), CanExtend: i.CanExtend(now)}
}

// OpenWindow is « Ajouter un nouvel appareil (5 min) », Wi-Fi closed
// (RFC-007 D4): the closed networks go to Disabled, the allow rules kept, and
// the deadline is stored. A window already running is left as it is.
func (uc *WiFiLock) OpenWindow(ctx context.Context, in MACFilterInput) (WiFiWindow, error) {
	s, err := uc.session(ctx, in)
	if err != nil {
		return WiFiWindow{}, err
	}
	now := uc.clock.Now()
	if s.intent.WindowOpen(now) {
		return uc.window(s.intent), nil
	}
	intent, err := s.intent.StartWindow(now)
	if err != nil {
		return WiFiWindow{}, err
	}
	aps := s.closedAPs()
	if err := s.al.SetWiFiMode(ctx, aps, domain.WiFiModeDisabled); err != nil {
		uc.log.Warnf("Fenêtre d'ajout pas ouverte : %v", err)
		return WiFiWindow{}, err
	}
	if err := uc.store.SaveWiFiLockIntent(ctx, s.routerID, intent); err != nil {
		return WiFiWindow{}, err
	}
	uc.log.Infof("Fenêtre d'ajout ouverte pour %d min sur %s : un nouvel appareil peut se connecter",
		int(domain.WiFiWindowStep/time.Minute), s.names(aps))
	return uc.window(intent), nil
}

// ExtendWindow is « Encore 5 min »: the deadline moves, never past 15
// minutes from the window's start. The box is not reached: it stays open.
func (uc *WiFiLock) ExtendWindow(ctx context.Context, in MACFilterInput) (WiFiWindow, error) {
	routerID := RouterID(in.BaseURL)
	cur, err := uc.store.WiFiLockIntent(ctx, routerID)
	if err != nil {
		return WiFiWindow{}, err
	}
	intent, err := cur.ExtendWindow(uc.clock.Now())
	if err != nil {
		return uc.window(cur), err
	}
	if err := uc.store.SaveWiFiLockIntent(ctx, routerID, intent); err != nil {
		return WiFiWindow{}, err
	}
	w := uc.window(intent)
	uc.log.Infof("Fenêtre d'ajout prolongée : encore %d min", w.MinutesLeft)
	return w, nil
}

// CloseWindow is « Refermer maintenant »: the closed networks go back to
// Allow and the window is forgotten.
func (uc *WiFiLock) CloseWindow(ctx context.Context, in MACFilterInput) error {
	s, err := uc.session(ctx, in)
	if err != nil {
		return err
	}
	if !s.intent.Closed || s.intent.WindowUntil.IsZero() {
		return domain.ErrNoAddWindow
	}
	return uc.reclose(ctx, s, "Fenêtre d'ajout arrêtée : Wi-Fi refermé")
}

// reclose ends the add window: a mode flip back to Allow, the rules kept.
func (uc *WiFiLock) reclose(ctx context.Context, s *lockSession, line string) error {
	aps := s.closedAPs()
	if err := s.al.SetWiFiMode(ctx, aps, domain.WiFiModeAllow); err != nil {
		uc.log.Warnf("Le Wi-Fi n'a pas pu être refermé : %v", err)
		return err
	}
	intent := s.intent.EndWindow()
	if err := uc.store.SaveWiFiLockIntent(ctx, s.routerID, intent); err != nil {
		return err
	}
	s.intent = intent
	uc.log.Infof("%s sur %s", line, s.names(aps))
	return nil
}

// TickIfDue is Tick for whoever lists the devices (the phone's watch
// service, the app back in the foreground, the relay): it reaches the box
// once an add window is past its deadline (stored in the database, so a
// killed app closes it again on its next start), and reads a reserved box at
// most every WiFiLookEvery otherwise, to see it opened outside Kergui
// (#132). A Wi-Fi the household left open is never read.
func (uc *WiFiLock) TickIfDue(ctx context.Context, in MACFilterInput) (WiFiTick, error) {
	routerID := RouterID(in.BaseURL)
	intent, err := uc.store.WiFiLockIntent(ctx, routerID)
	if err != nil {
		return WiFiTick{}, err
	}
	now := uc.clock.Now()
	if reserved, err := uc.reservedHere(ctx, routerID, intent); err != nil || !reserved {
		return WiFiTick{}, err
	}
	if !intent.WindowDue(now) {
		uc.mu.Lock()
		last, ok := uc.looked[routerID]
		due := !ok || now.Sub(last) >= WiFiLookEvery || now.Before(last)
		if due {
			uc.looked[routerID] = now
		}
		uc.mu.Unlock()
		if !due {
			return WiFiTick{}, nil
		}
	}
	return uc.Tick(ctx, in)
}

// Tracks reports whether a change of mac's state is the closed Wi-Fi's
// business (SetTrust): the household closed its Wi-Fi, or mac is
// « déconnecté du Wi-Fi ». Otherwise a host may keep its plain block and
// approval. It reads the stored intent only, never the box.
func (uc *WiFiLock) Tracks(ctx context.Context, baseURL string, mac domain.MAC) (bool, error) {
	routerID := RouterID(baseURL)
	intent, err := uc.store.WiFiLockIntent(ctx, routerID)
	if err != nil || intent.Closed {
		return intent.Closed, err
	}
	cut, err := uc.store.WiFiCutMACs(ctx, routerID)
	return slices.ContainsFunc(cut, mac.Equal), err
}

// WiFiTick is what one round of the watch did.
type WiFiTick struct {
	// Reclosed: an add window was over, the Wi-Fi is closed again.
	Reclosed bool
	// FoundOpen: closed by the household, found open without a window nor
	// a Kergui action to explain it (#132).
	FoundOpen bool
	// Alert: that opening is new, the household is to be told now: « Le
	// Wi-Fi a été ouvert en dehors de Kergui. Le refermer ? ». Once per
	// opening, a restarted core included.
	Alert bool
}

// Tick is one round of whoever polls the box (the relay, the phone's watch
// service, the app back in the foreground; RFC-007 D4). An add window past
// its deadline is closed again. A box the household closed and that is found
// open without a window is never closed by kergui (#132): the opening is
// stored and written in the journal once, the household told once
// (WiFiTick.Alert), and auto-reject runs again until the Wi-Fi is reserved
// again, by « Le refermer » (Close) or on the box. An open Wi-Fi does not
// reach the box.
func (uc *WiFiLock) Tick(ctx context.Context, in MACFilterInput) (WiFiTick, error) {
	routerID := RouterID(in.BaseURL)
	intent, err := uc.store.WiFiLockIntent(ctx, routerID)
	if err != nil {
		return WiFiTick{}, err
	}
	if reserved, err := uc.reservedHere(ctx, routerID, intent); err != nil || !reserved {
		return WiFiTick{}, err
	}
	s, err := uc.session(ctx, in)
	if err != nil {
		return WiFiTick{}, err
	}
	if s.intent.WindowDue(uc.clock.Now()) {
		if err := uc.reclose(ctx, s, "Fenêtre d'ajout terminée : Wi-Fi refermé"); err != nil {
			return WiFiTick{}, err
		}
		return WiFiTick{Reclosed: true}, nil
	}
	w, key, err := uc.watched(ctx, s)
	if err != nil || !w.intent.Closed {
		return WiFiTick{}, err
	}
	return uc.noteFoundOpen(ctx, w, key, !w.boxClosed())
}

// wishKey is where a relay's core keeps the household's wish the owner's
// phone signed (AdoptIntent, #132), beside its own intent: only the « found
// open » watch reads it. The relay's own intent — what Tracks, SetTrust and
// auto-reject read — stays what the relay itself did, so a block through
// the relay never rebuilds the allow list from the relay's approvals.
func wishKey(routerID string) string { return routerID + "#owner-wish" }

// reservedHere reports whether the box's Wi-Fi is reserved to the house as
// far as this core knows, with no add window running: its own intent, or
// the owner's signed wish when that is later (a relay's core).
func (uc *WiFiLock) reservedHere(ctx context.Context, routerID string, own domain.WiFiLockIntent) (bool, error) {
	if own.Closed {
		return !own.WindowOpen(uc.clock.Now()), nil
	}
	wish, err := uc.store.WiFiLockIntent(ctx, wishKey(routerID))
	return err == nil && wish.Closed && wish.Since.After(own.Since), err
}

// watched is the wish an open box is judged against (#132), with the key it
// is stored under: this core's own intent, or the owner's signed wish when
// it is later and no add window of this core's runs. s is copied, the box
// as read.
func (uc *WiFiLock) watched(ctx context.Context, s *lockSession) (*lockSession, string, error) {
	wish, err := uc.store.WiFiLockIntent(ctx, wishKey(s.routerID))
	if err != nil {
		return s, s.routerID, err
	}
	if !wish.Since.IsZero() && wish.Since.After(s.intent.Since) && s.intent.WindowUntil.IsZero() {
		w := *s
		w.intent = wish
		return &w, wishKey(s.routerID), nil
	}
	return s, s.routerID, nil
}

// noteFoundOpen keeps what the box says of a Wi-Fi the household reserved
// and no add window explains (#132): open, the opening is stored under key,
// journaled and told once (Alert); reserved again (on the box's page too),
// it is over. The wish is read again under the lock, so two rounds at once
// tell once.
func (uc *WiFiLock) noteFoundOpen(ctx context.Context, s *lockSession, key string, open bool) (WiFiTick, error) {
	uc.noted.Lock()
	defer uc.noted.Unlock()
	cur, err := uc.store.WiFiLockIntent(ctx, key)
	if err != nil {
		return WiFiTick{FoundOpen: open}, err
	}
	if !cur.Closed || cur.WindowOpen(uc.clock.Now()) || cur.WindowDue(uc.clock.Now()) {
		return WiFiTick{}, nil // Kergui changed it meanwhile: its own doing
	}
	switch {
	case !open && cur.FoundOpen.IsZero(), open && !cur.FoundOpen.IsZero():
		s.intent = cur
		return WiFiTick{FoundOpen: open}, nil
	case !open:
		cur.FoundOpen = time.Time{}
		if err := uc.store.SaveWiFiLockIntent(ctx, key, cur); err != nil {
			return WiFiTick{}, err
		}
		s.intent = cur
		uc.log.Infof("Wi-Fi de nouveau réservé à la maison sur la box : le rejet automatique se met en pause")
		return WiFiTick{}, nil
	}
	cur.FoundOpen = uc.clock.Now()
	if err := uc.store.SaveWiFiLockIntent(ctx, key, cur); err != nil {
		return WiFiTick{FoundOpen: true}, err
	}
	s.intent = cur
	uc.log.Warnf("Le Wi-Fi a été ouvert en dehors de Kergui (page de la box, ou un téléphone à la maison) : " +
		"Kergui ne le referme pas de lui-même et propose « Le refermer » ; le rejet automatique reprend en attendant")
	return WiFiTick{FoundOpen: true, Alert: true}, nil
}

func (uc *WiFiLock) setRestoring(routerID string, v bool) {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	if v {
		uc.restoring[routerID] = true
	} else {
		delete(uc.restoring, routerID)
	}
}

func (uc *WiFiLock) isRestoring(routerID string) bool {
	uc.mu.Lock()
	defer uc.mu.Unlock()
	return uc.restoring[routerID]
}

// --- status -----------------------------------------------------------------

// WiFiLockStatus is what the button and the « Autorisés » tab show; the box
// is the truth for display (RFC-007 D4).
type WiFiLockStatus struct {
	State string
	// APs are the enabled networks as the box says.
	APs                      []domain.WiFiLockAP
	HouseholdAPs, VisitorAPs []string
	VisitorsClosed           bool
	Window                   WiFiWindow
	// Allowed is how many devices the closed networks list; Places as in
	// the preview.
	Allowed     int
	Places      int
	PlacesKnown bool
	// FoundOpen: the household closed it, the box is open with no window
	// nor Kergui action to explain it (#132); FoundOpenSince is when Kergui
	// first saw it so.
	FoundOpen      bool
	FoundOpenSince time.Time
	// Closed and Since are the stored intent: the household closed its
	// Wi-Fi, and when it last closed or opened it.
	Closed bool
	Since  time.Time
	// Cut are the devices « déconnectés du Wi-Fi » (D5).
	Cut []domain.MAC
	// Lists are the devices the household chose for each reserved network
	// (#160), nil when it never chose: every approved device on each.
	Lists map[string][]domain.MAC
	// Networks are the networks the reservation covers (#167): the ones the
	// household ticked, or every one it closes when it never chose.
	Networks []string
}

// Status reads the box and the stored intent. It writes nothing on the box;
// a box found open outside Kergui, or reserved again, is noted as Tick does.
func (uc *WiFiLock) Status(ctx context.Context, in MACFilterInput) (WiFiLockStatus, error) {
	s, err := uc.session(ctx, in)
	if err != nil {
		return WiFiLockStatus{}, err
	}
	closed := s.closedAPs()
	st := WiFiLockStatus{
		APs: s.box.APs, HouseholdAPs: s.householdAPs(), VisitorAPs: s.intent.VisitorAPs,
		VisitorsClosed: s.intent.VisitorsClosed, Window: uc.window(s.intent),
		Closed: s.intent.Closed, Since: s.intent.Since, Lists: s.intent.Lists, Networks: closed,
	}
	if len(s.intent.Pending) > 0 {
		// A try that could not be undone left rules: the next read clears
		// them (#160). The state is read all the same if it cannot.
		if err := uc.clearLeftovers(ctx, s); err != nil {
			uc.log.Warnf("Règles d'une réservation interrompue pas retirées : %v", err)
		}
	}
	if st.Cut, err = uc.store.WiFiCutMACs(ctx, s.routerID); err != nil {
		return WiFiLockStatus{}, err
	}
	st.Places, st.PlacesKnown = s.box.Places(closed)
	listed := macSet{}
	for _, id := range closed {
		for _, m := range s.box.Rules[id] {
			listed.add(m)
		}
	}
	st.Allowed = len(listed)
	now := uc.clock.Now()
	switch {
	case uc.isRestoring(s.routerID):
		st.State = WiFiStateBusy
	case s.intent.Closed && s.intent.WindowOpen(now):
		st.State = WiFiStateWindow
	case s.boxClosed():
		st.State = WiFiStateClosed
	default:
		st.State = WiFiStateOpen
	}
	if st.State == WiFiStateOpen || st.State == WiFiStateClosed {
		w, key, err := uc.watched(ctx, s)
		if err == nil && w.intent.Closed && !w.intent.WindowDue(now) {
			var tick WiFiTick
			tick, err = uc.noteFoundOpen(ctx, w, key, st.State == WiFiStateOpen && !w.boxClosed())
			st.FoundOpen = tick.FoundOpen
			if st.FoundOpen {
				st.FoundOpenSince = w.intent.FoundOpen
			}
		}
		if err != nil {
			uc.log.Warnf("Ouverture du Wi-Fi en dehors de Kergui pas notée : %v", err)
		}
	}
	return st, nil
}

// --- D5: Autoriser, À vérifier, Bloquer, Débloquer --------------------------

// WiFiTrustInput is one device's new state (RFC-007 D1, D5). Débloquer is
// To: domain.TrustToCheck.
type WiFiTrustInput struct {
	MACFilterInput
	MAC domain.MAC
	To  domain.DeviceTrust
	// CutWiFi, with TrustBlocked: « Le déconnecter aussi du Wi-Fi ».
	CutWiFi bool
	// APs, with TrustAuthorised while the Wi-Fi is reserved: the reserved
	// networks the device is added to (#160), the household's choice
	// (« sur quel réseau ? », by default the one it connects to). Empty:
	// every reserved network.
	APs []string
}

// lockMode is how the Wi-Fi is for D5: closed (the box in Allow as asked),
// in an add window (one past its deadline and not closed again yet
// included: the re-close keeps the rules), or open (found open included:
// the box is the truth).
func (uc *WiFiLock) lockMode(s *lockSession) string {
	switch {
	case !s.intent.Closed:
		return WiFiStateOpen
	case !s.intent.WindowUntil.IsZero() && s.inMode(s.closedAPs(), domain.WiFiModeDisabled):
		return WiFiStateWindow
	case s.boxClosed():
		return WiFiStateClosed
	}
	return WiFiStateOpen
}

// SetTrust writes the box side of a device's new state (RFC-007 D5):
//
//	| Action             | Wi-Fi ouvert                          | Wi-Fi fermé (or add window)          |
//	| Autoriser          | nothing on the box                    | + allow rule on each closed network  |
//	| À vérifier         | nothing on the box                    | allow rule removed (refused)         |
//	| Bloquer            | firewall rule                         | firewall rule + allow rule removed   |
//	| + déconnecter Wi-Fi| + refusal on each household network   | kept in kergui, written at the open  |
//	| Débloquer          | firewall rule and refusal removed     | firewall rule removed, flag forgotten|
//
// Authorising or checking a blocked device unblocks it. This phone can be
// neither blocked, nor « À vérifier » while the Wi-Fi is closed. The host
// records the approval itself; the allow list is built from its approvals,
// with this device's new state.
func (uc *WiFiLock) SetTrust(ctx context.Context, in WiFiTrustInput) error {
	mac := in.MAC
	if mac.IsZero() {
		return domain.ErrInvalidMAC
	}
	gw, err := loggedInGateway(ctx, uc.factory, uc.vault, uc.disco, routerTarget(in.MACFilterInput))
	if err != nil {
		return err
	}
	routerID := RouterID(in.BaseURL)
	s := &lockSession{gw: gw, routerID: routerID, baseURL: in.BaseURL}
	mode := WiFiStateOpen
	if al, ok := gw.(port.WiFiAllowList); ok {
		s.al = al
		if s.box, err = al.WiFiLockBox(ctx); err != nil {
			return err
		}
		if s.intent, err = uc.store.WiFiLockIntent(ctx, routerID); err != nil {
			return err
		}
		mode = uc.lockMode(s)
	}
	m, err := uc.members(ctx, s)
	if err != nil {
		return err
	}
	if mac == m.self && (in.To == domain.TrustBlocked || (in.To == domain.TrustToCheck && mode != WiFiStateOpen)) {
		return &domain.SelfLockoutError{Reason: domain.SelfLockoutDevice, Target: mac.String()}
	}
	name := mac.String()
	wasCut := m.cut.has(mac)

	switch in.To {
	case domain.TrustAuthorised, domain.TrustToCheck:
		if m.firewall.has(mac) {
			if err := gw.Unblock(ctx, mac); err != nil {
				return err
			}
			m.firewall.drop(mac)
			uc.log.Infof("Internet rendu à %s", name)
		}
		if wasCut {
			if err := uc.store.SetWiFiCut(ctx, routerID, mac, false); err != nil {
				return err
			}
			m.cut.drop(mac)
		}
		m.blocked.drop(mac)
		if in.To == domain.TrustAuthorised {
			m.approved.add(mac)
		} else {
			m.approved.drop(mac)
		}
		if mode != WiFiStateOpen {
			ch := listChange{drop: mac}
			if in.To == domain.TrustAuthorised {
				ch = listChange{add: mac, aps: in.APs}
			}
			if err := uc.writeAllowList(ctx, s, m, mode, ch); err != nil {
				return err
			}
		} else if wasCut || s.al != nil && slices.ContainsFunc(banRefusals(s.box, s.householdAPs()), mac.Equal) {
			if err := uc.unrefuse(ctx, s, m, mac); err != nil {
				return err
			}
		}
		if in.To == domain.TrustAuthorised {
			uc.log.Infof("%s autorisé", name)
		} else {
			uc.log.Infof("%s à vérifier", name)
		}
		return nil

	case domain.TrustBlocked:
		if !m.firewall.has(mac) {
			if err := blockFirewall(ctx, gw, in.BaseURL, mac, uc.purge, uc.log); err != nil {
				return err
			}
			m.firewall.add(mac)
		}
		m.blocked.add(mac)
		m.approved.drop(mac)
		if in.CutWiFi != wasCut {
			if err := uc.store.SetWiFiCut(ctx, routerID, mac, in.CutWiFi); err != nil {
				return err
			}
			if in.CutWiFi {
				m.cut.add(mac)
			} else {
				m.cut.drop(mac)
			}
		}
		switch {
		case mode != WiFiStateOpen:
			if err := uc.writeAllowList(ctx, s, m, mode, listChange{drop: mac}); err != nil {
				return err
			}
		case in.CutWiFi:
			if err := uc.refuse(ctx, s, m, mac); err != nil {
				return err
			}
		case wasCut:
			if err := uc.unrefuse(ctx, s, m, mac); err != nil {
				return err
			}
		}
		switch {
		case in.CutWiFi && mode != WiFiStateOpen:
			uc.log.Infof("%s bloqué : internet coupé ; déconnecté du Wi-Fi (retenu dans Kergui, le Wi-Fi fermé le refuse déjà)", name)
		case in.CutWiFi:
			uc.log.Infof("%s bloqué : internet coupé et déconnecté du Wi-Fi", name)
		default:
			uc.log.Infof("%s bloqué : internet coupé", name)
		}
		return nil
	}
	return fmt.Errorf("%w: état %q inconnu", domain.ErrInvalidInput, in.To)
}

// refuse writes mac's Wi-Fi refusal while the Wi-Fi is open: in Ban through
// ApplyWiFiLock on a box with an allow list (#106), WiFiBlock elsewhere.
func (uc *WiFiLock) refuse(ctx context.Context, s *lockSession, m members, mac domain.MAC) error {
	if s.al != nil {
		return uc.writeRefusals(ctx, s, m, s.householdAPs(), mac, domain.MAC{})
	}
	w, ok := s.gw.(port.WiFiAccessControl)
	if !ok {
		return fmt.Errorf("%w: adapter %s has no Wi-Fi access control", domain.ErrNotImplemented, s.gw.Meta().ID)
	}
	return refuseWithPurge(ctx, s.gw, s.baseURL, mac, uc.purge, uc.log, nil, func() error { return w.WiFiBlock(ctx, mac) })
}

// unrefuse removes mac's Wi-Fi refusal while the Wi-Fi is open.
func (uc *WiFiLock) unrefuse(ctx context.Context, s *lockSession, m members, mac domain.MAC) error {
	if s.al != nil {
		return uc.writeRefusals(ctx, s, m, s.householdAPs(), domain.MAC{}, mac)
	}
	w, ok := s.gw.(port.WiFiAccessControl)
	if !ok {
		return nil // no Wi-Fi access control: nothing was refused there
	}
	return w.WiFiUnblock(ctx, mac)
}

// listChange is one device added to some reserved networks (aps; empty:
// all of them) or taken off all of them.
type listChange struct {
	add, drop domain.MAC
	aps       []string
}

// writeAllowList converges the closed networks to the household's allow list
// as m now says, in Allow, or in Disabled during an add window. Once the
// household chose network by network (#160), or names the networks of the
// device it authorises, the lists are kept per network and only ch changes
// them: the box writes that device's rules and nothing else.
func (uc *WiFiLock) writeAllowList(ctx context.Context, s *lockSession, m members, mode string, ch listChange) error {
	boxMode := domain.WiFiModeAllow
	if mode == WiFiStateWindow {
		boxMode = domain.WiFiModeDisabled
	}
	closed := s.closedAPs()
	lists := onlyOn(s.intent.Lists, closed)
	if lists != nil || len(ch.aps) > 0 {
		next := map[string][]domain.MAC{}
		for _, ap := range closed {
			l, ok := lists[ap]
			if !ok {
				l = s.box.Rules[ap] // what the box holds there
			}
			set := newMACSet(l)
			if !ch.drop.IsZero() {
				set.drop(ch.drop)
			}
			if !ch.add.IsZero() && (len(ch.aps) == 0 || slices.Contains(ch.aps, ap)) {
				set.add(ch.add)
			}
			next[ap] = set.list()
		}
		target, err := domain.HouseholdAllowLists(closed, boxMode, m.household(), next)
		if err != nil {
			return err
		}
		if err := s.box.CheckFits(target); err != nil {
			uc.log.Warnf("La liste Wi-Fi de la box est pleine (%v)", err)
			return err
		}
		if err := s.al.ApplyWiFiLock(ctx, target); err != nil {
			return err
		}
		intent := s.intent
		intent.Lists = target.Lists
		if err := uc.store.SaveWiFiLockIntent(context.WithoutCancel(ctx), s.routerID, intent); err != nil {
			return err
		}
		s.intent = intent
		return nil
	}
	if uc.approvals == nil {
		return ErrNoApprovals
	}
	target, err := domain.HouseholdAllowList(closed, boxMode, m.household())
	if err != nil {
		return err
	}
	if err := s.box.CheckFits(target); err != nil {
		uc.log.Warnf("La liste Wi-Fi de la box est pleine (%v)", err)
		return err
	}
	return s.al.ApplyWiFiLock(ctx, target)
}
