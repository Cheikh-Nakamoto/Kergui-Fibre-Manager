package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
)

// The reserved Wi-Fi (RFC-007 D4, D9, #109), in the owner's words (#111):
// « Réservé à la maison », « Ouvert avec mot de passe », « Ajout d'appareil ».
// Never « Wi-Fi ouvert » nor « Wi-Fi fermé »: in everyday French the first
// has no password and the second is off.

// ComposeWiFiLeftOpen is the WhatsApp message 10 minutes after an add window
// nobody closed again (no relay to do it, the box model's writes not yet
// validated, the phone away).
func ComposeWiFiLeftOpen() string {
	return "Kergui : votre Wi-Fi est resté ouvert avec mot de passe. L'ajout d'appareil est terminé depuis 10 minutes, " +
		"mais personne n'a réservé à nouveau le Wi-Fi à la maison : toute personne qui a le mot de passe peut entrer.\n\n" +
		"Ouvrez Kergui et touchez « Réserver mon Wi-Fi à la maison »."
}

// PushTitleWiFiLeftOpen and ComposePushWiFiLeftOpen are the same news in a
// notification.
const PushTitleWiFiLeftOpen = "Votre Wi-Fi est resté ouvert avec mot de passe"

// ComposePushWiFiLeftOpen is the notification's line.
func ComposePushWiFiLeftOpen() string {
	return "L'ajout d'appareil est terminé : réservez à nouveau votre Wi-Fi à la maison."
}

// ReplyReserveAgain is the short reply that answers ComposeWiFiFoundOpen.
const ReplyReserveAgain = "REFERMER"

// ComposeWiFiFoundOpen is the WhatsApp message when the Wi-Fi the household
// reserved to the house is found open outside Kergui (#132, the owner's
// decision on #106): the box's page, or a phone at home. Kergui never closes
// it on its own; it asks.
func ComposeWiFiFoundOpen() string {
	return "Kergui : le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ?\n\n" +
		"Il était réservé à la maison : toute personne qui a le mot de passe peut maintenant entrer. " +
		"Kergui ne le referme pas tout seul. En attendant, le rejet automatique reprend s'il est activé.\n\n" +
		"Répondez " + ReplyReserveAgain + " pour le réserver à nouveau à la maison, ou ouvrez Kergui et touchez « Le refermer »."
}

// PushTitleWiFiFoundOpen and ComposePushWiFiFoundOpen are the same news in
// a notification.
const PushTitleWiFiFoundOpen = "Le Wi-Fi a été ouvert en dehors de Kergui"

// ComposePushWiFiFoundOpen is the notification's line.
func ComposePushWiFiFoundOpen() string {
	return "Le refermer ? Ouvrez Kergui et touchez « Le refermer »."
}

// The answers to « REFERMER » (#132).
const (
	// ComposeReservedAgain: the relay reserved the Wi-Fi again.
	ComposeReservedAgain = "✅ Votre Wi-Fi est de nouveau réservé à la maison."
	// ComposeNothingToReserve: no reserved Wi-Fi of the household is found
	// open now (reserved again already, or opened by the household itself).
	ComposeNothingToReserve = "Votre Wi-Fi n'est pas ouvert en dehors de Kergui en ce moment : rien à refermer."
	// ComposeReservePending: the relay has not answered yet.
	ComposeReservePending = "⏳ Demande envoyée, en attente de la box. Vous verrez le résultat dans l'application Kergui."
)

// ComposeReserveRefused says why « REFERMER » did not reserve the Wi-Fi
// again. code is the relay's refusal code.
func ComposeReserveRefused(code string) string {
	head := "❌ Le Wi-Fi n'a pas été réservé à nouveau : "
	switch code {
	case "unverified":
		return head + "Kergui ne peut pas encore le faire par message sur cette box. Ouvrez Kergui et touchez « Le refermer »."
	case "owner_at_home":
		return head + "quelqu'un de la maison utilise Kergui en ce moment. Ouvrez Kergui et touchez « Le refermer »."
	case "not_found_open":
		return ComposeNothingToReserve
	}
	return head + "la box a refusé la demande. Ouvrez Kergui et touchez « Le refermer »."
}

// ComposeReservedWiFi answers « OK » while the Wi-Fi is reserved to the
// house and no add window runs (audit R11): an approval must reach the box,
// and only the app, or « OK » during the window, can do it.
const ComposeReservedWiFi = "Votre Wi-Fi est réservé à la maison : ouvrez Kergui et touchez Ajouter un appareil."

// ComposeAdmitPending answers an « OK » during the window the relay has not
// confirmed yet.
func ComposeAdmitPending(d domain.AlertDevice) string {
	return "⏳ " + nameOf(d).definite() + " : demande envoyée, en attente de la box. " +
		"Vous verrez le résultat dans l'application Kergui."
}

// ComposeAdmitRefused says why an « OK » during the window did not let the
// device in. code is the relay's refusal code.
func ComposeAdmitRefused(d domain.AlertDevice, code string) string {
	n := nameOf(d)
	head := "❌ " + n.definite() + " n'a pas été autorisé" + n.e() + " : "
	switch code {
	case "not_arrived", "not_present":
		return head + "Kergui ne l'a pas vu" + n.e() + " arriver pendant l'ajout d'appareil. Ouvrez Kergui pour l'autoriser."
	case "no_window", "window_over", "window_box", "window_invalid":
		return head + "l'ajout d'appareil est terminé. " + ComposeReservedWiFi
	case "unverified":
		return head + "Kergui ne peut pas encore autoriser un appareil par message sur cette box. Ouvrez Kergui pour l'autoriser."
	case "owner_at_home":
		return head + "quelqu'un de la maison utilise Kergui en ce moment. Ouvrez Kergui pour l'autoriser."
	}
	return head + "la box a refusé la demande. Ouvrez Kergui pour l'autoriser."
}

// WiFiLeftOpen tells a household, once per add window, that its Wi-Fi
// stayed open after it: on WhatsApp to every number that wants alerts, and
// to every installation of the app. The relay's heartbeats repeat it every
// 20 seconds; the claim on (household, deadline) is what makes it once.
func (uc Alerts) WiFiLeftOpen(ctx context.Context, tenantID string, until time.Time) error {
	claimed, err := uc.Repo.ClaimWiFiLeftOpen(ctx, tenantID, until, uc.Now().UTC())
	if err != nil || !claimed {
		return err
	}
	err = uc.tellHousehold(ctx, tenantID, ComposeWiFiLeftOpen(), domain.PushMessage{Title: PushTitleWiFiLeftOpen,
		Body: ComposePushWiFiLeftOpen(), Data: map[string]string{"kind": "wifi_left_open", "tenantId": tenantID}})
	if uc.Log != nil {
		uc.Log.Info("alerts: the household's Wi-Fi stayed open after an add window", "tenant_id", tenantID, "deadline", until)
	}
	return err
}

// WiFiFoundOpen tells a household, once per opening, that the Wi-Fi it
// reserved to the house was opened outside Kergui (#132): on WhatsApp, with
// the short reply « REFERMER », and to every installation of the app. The
// claim on (household, since) makes it once, whatever the heartbeats repeat.
func (uc Alerts) WiFiFoundOpen(ctx context.Context, tenantID string, since time.Time) error {
	claimed, err := uc.Repo.ClaimWiFiFoundOpen(ctx, tenantID, since, uc.Now().UTC())
	if err != nil || !claimed {
		return err
	}
	err = uc.tellHousehold(ctx, tenantID, ComposeWiFiFoundOpen(), domain.PushMessage{Title: PushTitleWiFiFoundOpen,
		Body: ComposePushWiFiFoundOpen(), Data: map[string]string{"kind": "wifi_found_open", "tenantId": tenantID}})
	if uc.Log != nil {
		uc.Log.Info("alerts: the household's reserved Wi-Fi was opened outside Kergui", "tenant_id", tenantID, "since", since)
	}
	return err
}

// tellHousehold sends one piece of news on WhatsApp to every number of the
// household that wants alerts, and to every installation of the app.
func (uc Alerts) tellHousehold(ctx context.Context, tenantID, text string, msg domain.PushMessage) error {
	optIns, err := uc.Repo.ActiveOptIns(ctx, tenantID)
	if err != nil {
		return err
	}
	var failed error
	for _, o := range optIns {
		if _, err := uc.Notifier.Send(ctx, o.Phone, domain.OutboundMessage{Text: text}); err != nil {
			failed = errors.Join(failed, fmt.Errorf("whatsapp %s: %w", o.Phone.Masked(), err))
		}
	}
	if uc.Pusher != nil && uc.Targets != nil {
		targets, err := uc.Targets.For(ctx, tenantID)
		if err != nil {
			return errors.Join(failed, err)
		}
		for _, t := range targets {
			err := uc.Pusher.Push(ctx, t, msg)
			switch {
			case errors.Is(err, domain.ErrPushTokenGone):
				_ = uc.Targets.Forget(ctx, t.Token)
			case err != nil:
				failed = errors.Join(failed, fmt.Errorf("push: %w", err))
			}
		}
	}
	return failed
}
