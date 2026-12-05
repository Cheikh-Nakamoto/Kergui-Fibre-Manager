package diagnostics

// The admins' WhatsApp alert (issue #176): a group seen for the first time,
// or fixed and back, is told to the complaints' admin numbers (the
// complaint_admins setting, set on the back-office's « Plaintes » page)
// through the back-office's WhatsApp queue and its pace, with a link to the
// group's page in the back-office.
//
// The module tells a group at most once in SignalQuiet, and never an ignored
// one. Anyone may report without an account, so made-up codes could open
// groups by the hundred: past MaxAlertsPerDay alerts in 24 hours the rest
// are dropped (the back-office still lists them), so the queue the
// customers' answers wait in never fills with them.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/messages"
)

// MaxAlertsPerDay is how many groups one hub tells the admins of in 24
// hours.
const MaxAlertsPerDay = 20

// ErrTooManyAlerts is an alert dropped past MaxAlertsPerDay.
var ErrTooManyAlerts = errors.New("diagnostics: too many WhatsApp alerts today, this one is dropped")

// Queue is the back-office's WhatsApp queue (the messages module).
type Queue interface {
	EnqueueWhatsApp(ctx context.Context, d messages.Direct) error
}

// WhatsAppAlerts is the Notifier that tells the admins on WhatsApp.
type WhatsAppAlerts struct {
	// Admins are the numbers told, in E.164: the complaints' admins.
	Admins func(ctx context.Context) ([]string, error)
	Queue  Queue
	// BackOffice is the back-office's base URL: a group's page is
	// <BackOffice>/erreurs/<id>.
	BackOffice string
	Now        func() time.Time

	mu sync.Mutex
	// told are the alerts of the last 24 hours, for MaxAlertsPerDay.
	told []time.Time
}

// Notify queues the signal's text to each admin number. Its ref names the
// group, the signal and the report that raised it: one report raises one
// signal, so a ref is never queued twice for one admin.
func (a *WhatsAppAlerts) Notify(ctx context.Context, s Signal) error {
	if s.Group.Status == StatusIgnored {
		return nil
	}
	numbers, err := a.Admins(ctx)
	if err != nil {
		return err
	}
	if len(numbers) == 0 {
		return nil
	}
	if !a.allow() {
		return ErrTooManyAlerts
	}
	text := AlertText(s, a.BackOffice)
	ref := fmt.Sprintf("error-group:%s:%s:%s", s.Group.ID, s.Kind, s.Report.ID)
	// The report's request may end before the queue is written.
	ctx = context.WithoutCancel(ctx)
	var errs []error
	for _, n := range numbers {
		phone, err := alertsdomain.ParsePhone(n)
		if err != nil {
			errs = append(errs, fmt.Errorf("admin number %s: %w", alertsdomain.Phone(n).Masked(), err))
			continue
		}
		if err := a.Queue.EnqueueWhatsApp(ctx, messages.Direct{Phone: phone, Text: text, Ref: ref}); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// allow counts one more alert in the last 24 hours, unless there are
// MaxAlertsPerDay already.
func (a *WhatsAppAlerts) allow() bool {
	now := time.Now()
	if a.Now != nil {
		now = a.Now()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.told[:0]
	for _, t := range a.told {
		if now.Sub(t) < 24*time.Hour {
			kept = append(kept, t)
		}
	}
	a.told = kept
	if len(a.told) >= MaxAlertsPerDay {
		return false
	}
	a.told = append(a.told, now)
	return true
}

// AlertText is what the admins read: « Nouvelle erreur Kergui : <title> ·
// build <n> · <phone>. <link> » for a new group, « Erreur revenue après
// correction (build <n>) : <title>. <link> » for a regression; the build is
// the report's, the link the group's page under backOffice.
func AlertText(s Signal, backOffice string) string {
	link := strings.TrimRight(backOffice, "/") + "/erreurs/" + url.PathEscape(s.Group.ID)
	if s.Kind == SignalRegression {
		return fmt.Sprintf("Erreur revenue après correction (build %d) : %s. %s", s.Report.App.Build, s.Group.Title, link)
	}
	what := fmt.Sprintf("%s · build %d", s.Group.Title, s.Report.App.Build)
	if phone := phoneModel(s.Report.Device); phone != "" {
		what += " · " + phone
	}
	return fmt.Sprintf("Nouvelle erreur Kergui : %s. %s", what, link)
}

// phoneModel is « OPPO CPH2307 »: the maker, unless the model already
// starts with it, then the model.
func phoneModel(d Device) string {
	maker, model := strings.TrimSpace(d.Manufacturer), strings.TrimSpace(d.Model)
	if maker != "" && strings.HasPrefix(strings.ToLower(model), strings.ToLower(maker)) {
		return model
	}
	return strings.TrimSpace(maker + " " + model)
}
