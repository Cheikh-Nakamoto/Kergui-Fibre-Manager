package usecase

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// The relay's side of the reserved Wi-Fi (RFC-007 D9, #109). The relay is
// another core, with its own database: it knows neither the household's
// approvals (#58, the hub's) nor the add window the owner's phone opened,
// only what the owner signed (internal/trust WiFiWindow). So these never
// rebuild the allow list from a list of their own: they add one address,
// take one off, or close the signed window's networks again, keeping every
// rule the box holds.

// relayAPs are the networks of ids (all of the box's when ids is empty) in
// one of modes.
func (s *lockSession) relayAPs(ids []string, modes ...string) []string {
	var out []string
	for _, ap := range s.box.APs {
		if (len(ids) == 0 || slices.Contains(ids, ap.ID)) && slices.Contains(modes, ap.Mode) {
			out = append(out, ap.ID)
		}
	}
	return out
}

// listed are the devices the box lists on aps, every one of them, and
// whether mac is on each.
func (s *lockSession) listed(aps []string, mac domain.MAC) (macSet, bool) {
	set, everywhere := macSet{}, len(aps) > 0
	for _, id := range aps {
		on := false
		for _, m := range s.box.Rules[id] {
			set.add(m)
			on = on || m == mac
		}
		everywhere = everywhere && on
	}
	return set, everywhere
}

// sameMode is the one mode aps share.
func (s *lockSession) sameMode(aps []string) (string, error) {
	mode := ""
	for _, id := range aps {
		ap, _ := s.box.AP(id)
		if mode != "" && ap.Mode != mode {
			return "", fmt.Errorf("%w: the networks are not in the same mode", domain.ErrInvalidInput)
		}
		mode = ap.Mode
	}
	return mode, nil
}

// Admit is the box side of « Autoriser » through the relay: WhatsApp « OK »
// during an add window, on the window's networks aps, or a co-owner away
// from home authorising a new phone, on the networks the box keeps reserved
// (aps empty). mac is added to their allow list, every rule kept, the mode
// left as it is. A network refusing devices (Ban) never gets one. False: the
// Wi-Fi is open there, and an authorisation writes nothing on the box (D5).
func (uc *WiFiLock) Admit(ctx context.Context, in MACFilterInput, mac domain.MAC, aps []string) (bool, error) {
	if mac.IsZero() {
		return false, domain.ErrInvalidMAC
	}
	s, err := uc.session(ctx, in)
	if err != nil {
		return false, err
	}
	targets := s.relayAPs(nil, domain.WiFiModeAllow)
	if len(aps) > 0 {
		targets = s.relayAPs(aps, domain.WiFiModeAllow, domain.WiFiModeDisabled)
	}
	if len(targets) == 0 {
		return false, nil
	}
	set, everywhere := s.listed(targets, mac)
	if everywhere {
		return true, nil
	}
	mode, err := s.sameMode(targets)
	if err != nil {
		return false, err
	}
	set.add(mac)
	target := domain.WiFiLockTarget{APs: targets, Mode: mode, MACs: set.list()}
	if err := s.box.CheckFits(target); err != nil {
		uc.log.Warnf("La liste Wi-Fi de la box est pleine (%v)", err)
		return false, err
	}
	if err := s.al.ApplyWiFiLock(ctx, target); err != nil {
		return false, err
	}
	uc.log.Infof("%s autorisé sur le Wi-Fi réservé à la maison", mac)
	return true, nil
}

// Withdraw takes mac off the allow list of the networks that list it (D5:
// « Couper internet » on a reserved Wi-Fi), every other rule kept. This
// device (the relay) is never taken off; a relay or an Owner phone it knows
// stays (#106). False: nothing to take off.
func (uc *WiFiLock) Withdraw(ctx context.Context, in MACFilterInput, mac domain.MAC) (bool, error) {
	if mac.IsZero() {
		return false, domain.ErrInvalidMAC
	}
	s, err := uc.session(ctx, in)
	if err != nil {
		return false, err
	}
	m, err := uc.members(ctx, s)
	if err != nil {
		return false, err
	}
	if mac == m.self {
		return false, &domain.SelfLockoutError{Reason: domain.SelfLockoutDevice, Target: mac.String()}
	}
	if m.always.has(mac) {
		uc.log.Infof("%s reste dans la liste du Wi-Fi réservé : relais ou téléphone du propriétaire", mac)
		return false, nil
	}
	var targets []string
	for _, id := range s.relayAPs(nil, domain.WiFiModeAllow, domain.WiFiModeDisabled) {
		if slices.ContainsFunc(s.box.Rules[id], mac.Equal) {
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		return false, nil
	}
	mode, err := s.sameMode(targets)
	if err != nil {
		return false, err
	}
	set, _ := s.listed(targets, mac)
	set.drop(mac)
	target := domain.WiFiLockTarget{APs: targets, Mode: mode, MACs: set.list()}
	if err := target.Validate(); err != nil {
		return false, err // never the last rule of a network in Allow (W2 bis)
	}
	if err := s.al.ApplyWiFiLock(ctx, target); err != nil {
		return false, err
	}
	uc.log.Infof("%s retiré de la liste du Wi-Fi réservé à la maison", mac)
	return true, nil
}

// EndWindowOn is the relay closing an add window again at the deadline the
// owner signed (D4): the window's networks aps still open (Disabled) go back
// to Allow, their rules kept. The relay itself goes in the list first when
// the owner's phone did not know its address, rather than shut the
// household's remote access out; a relay that cannot find itself on the box
// closes nothing. False: nothing was open.
func (uc *WiFiLock) EndWindowOn(ctx context.Context, in MACFilterInput, aps []string) (bool, error) {
	s, err := uc.session(ctx, in)
	if err != nil {
		return false, err
	}
	if len(aps) == 0 {
		return false, nil
	}
	targets, err := uc.allowAgain(ctx, s, aps, "Fenêtre d'ajout terminée")
	if err != nil || len(targets) == 0 {
		return false, err
	}
	if !s.intent.WindowUntil.IsZero() {
		if err := uc.store.SaveWiFiLockIntent(ctx, s.routerID, s.intent.EndWindow()); err != nil {
			return true, err
		}
	}
	uc.log.Infof("Ajout d'appareil terminé : Wi-Fi réservé à la maison à nouveau sur %s", s.names(targets))
	return true, nil
}

// ReserveAgain is « Le refermer » on WhatsApp (#132), run by the relay: the
// Wi-Fi the household reserved, found open outside Kergui, goes back to
// Allow on its networks still open (Disabled), the rules the box keeps, the
// relay itself first in them. The relay knows no approvals, so it never
// rebuilds the list. False: the household's Wi-Fi is not found open (not
// reserved, reserved again, or a window explains it), nothing is written.
func (uc *WiFiLock) ReserveAgain(ctx context.Context, in MACFilterInput) (bool, error) {
	s, err := uc.session(ctx, in)
	if err != nil {
		return false, err
	}
	now := uc.clock.Now()
	if s.intent.WindowOpen(now) || s.intent.WindowDue(now) {
		return false, nil
	}
	w, key, err := uc.watched(ctx, s)
	if err != nil || !w.intent.Closed || w.boxClosed() {
		return false, err
	}
	targets, err := uc.allowAgain(ctx, w, w.closedAPs(), "« Le refermer »")
	if err != nil || len(targets) == 0 {
		return false, err
	}
	intent := w.intent
	intent.FoundOpen = time.Time{}
	if err := uc.store.SaveWiFiLockIntent(ctx, key, intent); err != nil {
		return true, err
	}
	uc.log.Infof("« Le refermer » : Wi-Fi réservé à la maison à nouveau sur %s", s.names(targets))
	return true, nil
}

// allowAgain puts the networks of aps still open (Disabled) back to Allow,
// their rules kept, with this device (the relay) in them first, and returns
// them; none when none was open.
func (uc *WiFiLock) allowAgain(ctx context.Context, s *lockSession, aps []string, what string) ([]string, error) {
	targets := s.relayAPs(aps, domain.WiFiModeDisabled)
	if len(targets) == 0 {
		return nil, nil
	}
	me, ok, err := selfDevice(ctx, uc.self, s.gw, s.baseURL)
	if err != nil {
		return nil, err
	}
	if !ok {
		uc.log.Warnf("%s, mais le relais ne se trouve pas sur la box : le Wi-Fi reste ouvert", what)
		return nil, &domain.SelfLockoutError{Reason: domain.SelfLockoutAllowList}
	}
	set, everywhere := s.listed(targets, me.MAC)
	if everywhere {
		if err := s.box.CheckModeSwitch(targets, domain.WiFiModeAllow); err != nil {
			return nil, err
		}
		err = s.al.SetWiFiMode(ctx, targets, domain.WiFiModeAllow)
	} else {
		set.add(me.MAC)
		target := domain.WiFiLockTarget{APs: targets, Mode: domain.WiFiModeAllow, MACs: set.list()}
		if err = s.box.CheckFits(target); err == nil {
			err = s.al.ApplyWiFiLock(ctx, target)
		}
	}
	if err != nil {
		uc.log.Warnf("Le Wi-Fi n'a pas pu être réservé à nouveau : %v", err)
		return nil, err
	}
	return targets, nil
}

// AdoptIntent is the relay taking the household's wish the owner signed in
// the relay policy (RFC-007 D9, #132): reserved or open, its networks, since
// when. It is kept beside the relay's own intent (wishKey), the later one of
// the two deciding whether a box found open is told (watched). Nothing else
// reads it: a block through the relay stays the relay's own (#109), and the
// box is never written: a wish to reserve a box the relay finds open is
// « found open » at its next round, which tells the household. True: the
// wish changed.
func (uc *WiFiLock) AdoptIntent(ctx context.Context, baseURL string, w domain.WiFiLockIntent) (bool, error) {
	key := wishKey(RouterID(baseURL))
	cur, err := uc.store.WiFiLockIntent(ctx, key)
	if err != nil || w.Since.IsZero() || !cur.Since.IsZero() && !w.Since.After(cur.Since) {
		return false, err
	}
	next := domain.WiFiLockIntent{Closed: w.Closed, HouseholdAPs: w.HouseholdAPs, VisitorAPs: w.VisitorAPs,
		VisitorsClosed: w.VisitorsClosed, Networks: w.Networks, Since: w.Since}
	if err := uc.store.SaveWiFiLockIntent(ctx, key, next); err != nil {
		return false, err
	}
	if next.Closed {
		uc.log.Infof("Le propriétaire a réservé le Wi-Fi à la maison : le relais le surveille")
	} else {
		uc.log.Infof("Le propriétaire a rouvert le Wi-Fi avec le mot de passe : le relais le laisse ainsi")
	}
	return true, nil
}
