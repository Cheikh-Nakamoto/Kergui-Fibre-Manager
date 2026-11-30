package usecase

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	coredomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	alerts "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// pendingWindow is how far back the sweep looks for NabooPay orders whose
// webhook never arrived. A checkout nobody paid in two days is abandoned.
const pendingWindow = 48 * time.Hour

// Subscriptions lists the account's passes, one per box.
func (s *Service) Subscriptions(ctx context.Context, a domain.AccountID) ([]domain.Subscription, error) {
	return s.Store.ListSubscriptions(ctx, a)
}

// subscription reads the account's subscription on a box, or a fresh one.
func (s *Service) subscription(ctx context.Context, a domain.AccountID, b domain.BoxID) (domain.Subscription, error) {
	sub, err := s.Store.Subscription(ctx, a, b)
	if errors.Is(err, ErrNotFound) {
		return domain.Subscription{Account: a, BoxID: b, Tier: domain.TierFree}, nil
	}
	return sub, err
}

// CheckoutInput is a purchase: the phone number the pass is credited to
// (the app's signed-in account, or what the payer typed on the hub's
// purchase page), the box and the product code. BoxID may be empty: the
// pass then waits on the number's account and the first box the app binds
// gets it, as the web trial does (RFC-006).
type CheckoutInput struct {
	Phone    string
	BoxID    string
	PassCode string
}

// CheckoutResult is the hosted NabooPay page to open.
type CheckoutResult struct {
	OrderID     string
	CheckoutURL string
	AmountXOF   int64
	Pass        domain.Pass
	Account     domain.AccountID
}

// Checkout opens a NabooPay checkout for a pass. The account of the number
// is created if it does not exist yet: the purchase page sells to a number
// that may never have signed in, and the pass waits for it there.
func (s *Service) Checkout(ctx context.Context, in CheckoutInput) (CheckoutResult, error) {
	p, err := domain.ParsePhone(in.Phone)
	if err != nil {
		return CheckoutResult{}, err
	}
	var b domain.BoxID
	if raw := strings.TrimSpace(in.BoxID); raw != "" {
		if b, err = domain.ParseBoxID(raw); err != nil {
			return CheckoutResult{}, err
		}
	}
	cat, err := s.Catalogue(ctx)
	if err != nil {
		return CheckoutResult{}, err
	}
	pass, err := cat.ByCode(strings.TrimSpace(in.PassCode))
	if err != nil {
		return CheckoutResult{}, err
	}
	if s.Gateway == nil {
		return CheckoutResult{}, ErrPaymentsOff
	}
	now := s.now()
	acc, err := s.Store.EnsureAccount(ctx, Account{ID: domain.AccountID(uuid.NewString()), Phone: p, CreatedAt: now})
	if err != nil {
		return CheckoutResult{}, err
	}
	// A waiting pass has no box to check against: the domain's Credit
	// honours whatever it finds there at binding.
	sub := domain.Subscription{Account: acc.ID, Tier: domain.TierFree}
	if b != "" {
		if sub, err = s.subscription(ctx, acc.ID, b); err != nil {
			return CheckoutResult{}, err
		}
	}
	if err := sub.CanBuy(pass, now); err != nil {
		return CheckoutResult{}, err
	}
	return s.openCheckout(ctx, acc, b, pass)
}

func (s *Service) openCheckout(ctx context.Context, acc Account, b domain.BoxID, pass domain.Pass) (CheckoutResult, error) {
	desc := "Démarre à la connexion de l'application Kergui"
	if b != "" {
		desc = fmt.Sprintf("Box %s", b)
	}
	res, err := s.Gateway.CreateCheckout(ctx, port.CheckoutRequest{
		Label:       passLabel(pass),
		Description: desc,
		AmountXOF:   pass.PriceXOF,
		Phone:       string(acc.Phone),
		SuccessURL:  s.returnURL("success"),
		ErrorURL:    s.returnURL("error"),
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	pay := Payment{
		ID: uuid.NewString(), Provider: ProviderNabooPay, Reference: res.OrderID,
		Account: acc.ID, BoxID: b, PassCode: pass.Code, AmountXOF: res.AmountXOF, Days: pass.Days,
		Status: PaymentPending, CheckoutURL: res.CheckoutURL, CreatedAt: s.now(),
	}
	if err := s.Store.CreatePayment(ctx, pay); err != nil {
		return CheckoutResult{}, err
	}
	s.info("licensing: checkout opened", "account", acc.ID, "box", b, "pass", pass.Code, "order", res.OrderID)
	return CheckoutResult{
		OrderID: res.OrderID, CheckoutURL: res.CheckoutURL, AmountXOF: res.AmountXOF, Pass: pass, Account: acc.ID,
	}, nil
}

func (s *Service) returnURL(status string) string {
	if s.ReturnURL == "" {
		return ""
	}
	sep := "?"
	if strings.Contains(s.ReturnURL, "?") {
		sep = "&"
	}
	return s.ReturnURL + sep + "status=" + url.QueryEscape(status)
}

// passLabel is the product line on NabooPay's page.
func passLabel(p domain.Pass) string {
	tier := map[domain.Tier]string{domain.TierBasic: "Basic", domain.TierMax: "Max"}[p.Tier]
	term := map[domain.Term]string{
		domain.Term1Month: "1 mois", domain.Term3Months: "3 mois", domain.Term12Months: "12 mois",
	}[p.Term]
	return fmt.Sprintf("Kergui %s — %s", tier, term)
}

// CreditInput is one paid pass, whatever the channel: the NabooPay webhook
// or a verified Play purchase.
type CreditInput struct {
	Account domain.AccountID
	BoxID   domain.BoxID
	// PassCode is a catalogue pass ("max_3m"), or for ProviderPlay the Play
	// product id ("kergui_max").
	PassCode  string
	Provider  string
	Reference string // the provider's id of the purchase
	AmountXOF int64
	// Days is what the pass adds when the order kept the days it was sold
	// with (Payment.Days); 0 reads them from the catalogue.
	Days int
	// ExpiresAt is Play's expiry, required with ProviderPlay: a Play credit
	// sets the expiry to it instead of adding the pass's days.
	ExpiresAt time.Time
}

// credit is how one CreditInput changes a subscription: a pass credited
// for its days, or a Play period up to Play's expiry.
type credit struct {
	code string
	pass domain.Pass // not Play: the pass as sold
	play bool
	tier domain.Tier // Play
	exp  time.Time   // Play
	rate domain.Rate // the catalogue's Basic → Max ratio
}

func (c credit) apply(cur domain.Subscription, now time.Time) (domain.Subscription, error) {
	if c.play {
		return cur.ApplyPlay(c.tier, c.exp)
	}
	return cur.Credit(c.pass, c.rate, now)
}

func (s *Service) newCredit(ctx context.Context, in CreditInput) (credit, error) {
	cat, err := s.Catalogue(ctx)
	if err != nil {
		return credit{}, err
	}
	if in.Provider != ProviderPlay {
		// A pass off sale is still credited: it was paid for.
		pass, err := paidPass(cat, in.PassCode, in.Days, in.Provider)
		if err != nil {
			return credit{}, err
		}
		return credit{code: pass.Code, pass: pass, rate: cat.Rate()}, nil
	}
	tier, err := domain.PlayProductTier(in.PassCode)
	if err != nil {
		return credit{}, err
	}
	if in.ExpiresAt.IsZero() {
		return credit{}, errors.New("licensing: a Play credit needs Play's expiry")
	}
	return credit{code: strings.TrimSpace(in.PassCode), play: true, tier: tier, exp: in.ExpiresAt, rate: cat.Rate()}, nil
}

// CreditPass adds a paid pass to the account's subscription on the box,
// exactly once per (Provider, Reference). already is true for a replay.
func (s *Service) CreditPass(ctx context.Context, in CreditInput) (sub domain.Subscription, already bool, err error) {
	c, err := s.newCredit(ctx, in)
	if err != nil {
		return domain.Subscription{}, false, err
	}
	if in.Provider == "" || in.Reference == "" {
		return domain.Subscription{}, false, errors.New("licensing: a credit needs a provider and a reference")
	}
	// No box: a web purchase whose pass waits on the account (a Play
	// purchase always names its box).
	var b domain.BoxID
	if in.BoxID != "" || in.Provider == ProviderPlay {
		if b, err = domain.ParseBoxID(string(in.BoxID)); err != nil {
			return domain.Subscription{}, false, err
		}
	}
	err = s.Store.InAccount(ctx, in.Account, func(ctx context.Context) error {
		now := s.now()
		pay, err := s.Store.PaymentByRef(ctx, in.Provider, in.Reference)
		found := err == nil
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		if found {
			// A Play payment's box is not compared: the token's binding is
			// the authority on the box, and a transfer moves it.
			sameBox := pay.BoxID == b || in.Provider == ProviderPlay
			if pay.Account != in.Account || !sameBox || pay.PassCode != c.code {
				return ErrPaymentMismatch
			}
			// An order opened before the catalogue changed is credited
			// with the days it was sold with (issue #162).
			if !c.play && in.Days == 0 && pay.Days > 0 {
				c.pass.Days = pay.Days
			}
			if pay.Status == PaymentCredited {
				already = true
				if b == "" {
					return nil
				}
				sub, err = s.subscription(ctx, in.Account, b)
				return err
			}
		}
		if b == "" {
			// Paid and counted; BindBox applies it to the first box bound.
			sub = domain.Subscription{Account: in.Account, Tier: domain.TierFree}
		} else {
			cur, err := s.subscription(ctx, in.Account, b)
			if err != nil {
				return err
			}
			if sub, err = c.apply(cur, now); err != nil {
				return err
			}
			if err := s.Store.SaveSubscription(ctx, sub); err != nil {
				return err
			}
		}
		if found {
			return s.Store.SetPaymentStatus(ctx, pay.ID, PaymentCredited, now)
		}
		amount := in.AmountXOF
		if amount == 0 && in.Provider != ProviderSupport {
			amount = c.pass.PriceXOF
		}
		return s.Store.CreatePayment(ctx, Payment{
			ID: uuid.NewString(), Provider: in.Provider, Reference: in.Reference,
			Account: in.Account, BoxID: b, PassCode: c.code, AmountXOF: amount, Days: c.pass.Days,
			Status: PaymentCredited, CreatedAt: now, CreditedAt: &now,
		})
	})
	if err != nil {
		return domain.Subscription{}, false, err
	}
	if !already {
		s.info("licensing: pass credited", "account", in.Account, "box", b, "pass", c.code,
			"provider", in.Provider, "expires_at", sub.ExpiresAt, "waiting", b == "")
		// A Play subscription renews monthly: Play tells the buyer itself.
		if in.Provider != ProviderPlay {
			s.confirmCredit(ctx, in.Account, c.code, sub, b)
		}
	}
	return sub, already, nil
}

// confirmCredit tells the account's number over WhatsApp that its pass is
// paid: until when it runs on its box, or that it waits for the app. A
// message that cannot go out is logged; the credit stands.
func (s *Service) confirmCredit(ctx context.Context, a domain.AccountID, code string, sub domain.Subscription, b domain.BoxID) {
	tier, term, err := domain.ParsePassCode(code)
	if err != nil {
		return
	}
	pass := domain.Pass{Code: code, Tier: tier, Term: term}
	acc, err := s.Store.AccountByID(ctx, a)
	if err != nil {
		s.warn("licensing: pass confirmation not sent", "account", a, "error", err)
		return
	}
	if _, err := s.Sender.Send(ctx, acc.Phone, alerts.OutboundMessage{Text: creditText(pass, sub, b)}); err != nil {
		s.warn("licensing: pass confirmation not sent", "account", a, "error", err)
	}
}

func creditText(p domain.Pass, sub domain.Subscription, b domain.BoxID) string {
	if b == "" {
		return fmt.Sprintf("Kergui : merci, votre pass %s est payé et attend ce numéro. "+
			"Connectez-vous avec ce numéro dans l'application Kergui, sur votre box : il démarre à ce moment-là.", passLabel(p))
	}
	// Dakar is UTC all year, so the date in UTC is the household's date.
	return fmt.Sprintf("Kergui : merci, votre pass %s est actif sur la box %s jusqu'au %s. "+
		"L'application Kergui l'affiche à sa prochaine ouverture.",
		passLabel(p), b, sub.ExpiresAt.UTC().Format("02/01/2006 à 15h04"))
}

// bindWaitingPasses applies to box b, in the order they were paid, the
// passes waiting on the account. It returns the subscription on b and how
// many passes it bound. Each payment is bound once: binding again finds
// nothing waiting.
func (s *Service) bindWaitingPasses(ctx context.Context, a domain.AccountID, b domain.BoxID) (sub domain.Subscription, n int, err error) {
	cat, err := s.Catalogue(ctx)
	if err != nil {
		return sub, 0, err
	}
	err = s.Store.InAccount(ctx, a, func(ctx context.Context) error {
		waiting, err := s.Store.WaitingPasses(ctx, a)
		if err != nil || len(waiting) == 0 {
			return err
		}
		now := s.now()
		if sub, err = s.subscription(ctx, a, b); err != nil {
			return err
		}
		for _, pay := range waiting {
			// The days it was bought with, whatever the catalogue says now.
			pass, err := paidPass(cat, pay.PassCode, pay.Days, pay.Provider)
			if err != nil {
				return fmt.Errorf("licensing: waiting payment %s: %w", pay.ID, err)
			}
			if sub, err = sub.Credit(pass, cat.Rate(), now); err != nil {
				return err
			}
			if err := s.Store.BindPayment(ctx, pay.ID, b); err != nil {
				return err
			}
			n++
		}
		return s.Store.SaveSubscription(ctx, sub)
	})
	return sub, n, err
}

// SettleOrder acts on a NabooPay order the webhook named. The webhook is
// only a hint: the status is asked from NabooPay's API, as the kergui core
// does (Billing.RefreshByOrder), so a forged or replayed call cannot credit
// anything. credited is true when this call credited the pass.
func (s *Service) SettleOrder(ctx context.Context, orderID string) (credited bool, err error) {
	if orderID == "" || s.Gateway == nil {
		return false, nil
	}
	pay, err := s.Store.PaymentByRef(ctx, ProviderNabooPay, orderID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return s.settle(ctx, pay)
}

func (s *Service) settle(ctx context.Context, pay Payment) (bool, error) {
	if pay.Status != PaymentPending {
		return false, nil
	}
	st, err := s.Gateway.TransactionStatus(ctx, pay.Reference)
	if err != nil {
		return false, err
	}
	switch st {
	case coredomain.PaymentPaid:
		_, already, err := s.CreditPass(ctx, CreditInput{
			Account: pay.Account, BoxID: pay.BoxID, PassCode: pay.PassCode,
			Provider: pay.Provider, Reference: pay.Reference, AmountXOF: pay.AmountXOF, Days: pay.Days,
		})
		return err == nil && !already, err
	case coredomain.PaymentCancelled:
		return false, s.Store.SetPaymentStatus(ctx, pay.ID, PaymentCancelled, s.now())
	case coredomain.PaymentFailed:
		return false, s.Store.SetPaymentStatus(ctx, pay.ID, PaymentFailed, s.now())
	}
	return false, nil
}

// DefaultPendingTTL is how long a NabooPay order may stay pending before
// PurgeStalePending deletes it, at NabooPay and in the hub's base.
const DefaultPendingTTL = 3 * time.Minute

// PurgeStalePending deletes the NabooPay orders still pending after ttl:
// first at NabooPay (DELETE of the transaction, so the checkout link stops
// working), then the hub's row. NabooPay is asked first: an order paid in
// the meantime is credited, never deleted; one NabooPay already cancelled
// or failed is only removed from the base. When NabooPay refuses the
// delete, the row stays and the next round tries again. A webhook for a
// deleted order finds nothing and is ignored. It returns how many orders
// it deleted.
func (s *Service) PurgeStalePending(ctx context.Context, ttl time.Duration) (int, error) {
	if s.Gateway == nil || ttl <= 0 {
		return 0, nil
	}
	list, err := s.Store.StalePendingPayments(ctx, ProviderNabooPay, s.now().Add(-ttl), 50)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, p := range list {
		st, err := s.Gateway.TransactionStatus(ctx, p.Reference)
		if err != nil {
			errs = append(errs, fmt.Errorf("order %s: %w", p.Reference, err))
			continue
		}
		switch st {
		case coredomain.PaymentPaid:
			if _, err := s.settle(ctx, p); err != nil {
				errs = append(errs, fmt.Errorf("order %s: %w", p.Reference, err))
			}
			continue
		case coredomain.PaymentPending:
			if err := s.Gateway.CancelCheckout(ctx, p.Reference); err != nil {
				errs = append(errs, fmt.Errorf("order %s: delete at NabooPay: %w", p.Reference, err))
				continue
			}
		}
		if err := s.Store.DeletePendingPayment(ctx, p.ID); err != nil {
			if !errors.Is(err, ErrNotFound) {
				errs = append(errs, fmt.Errorf("order %s: %w", p.Reference, err))
			}
			continue
		}
		n++
		s.info("licensing: stale order deleted", "order", p.Reference, "age", s.now().Sub(p.CreatedAt).Round(time.Second).String())
	}
	return n, errors.Join(errs...)
}

// SettlePending asks NabooPay about the recent orders still pending: the
// safety net for a webhook that never arrived. It returns how many passes
// it credited.
func (s *Service) SettlePending(ctx context.Context) (int, error) {
	if s.Gateway == nil {
		return 0, nil
	}
	list, err := s.Store.PendingPayments(ctx, ProviderNabooPay, s.now().Add(-pendingWindow), 50)
	if err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, p := range list {
		ok, err := s.settle(ctx, p)
		if err != nil {
			errs = append(errs, fmt.Errorf("order %s: %w", p.Reference, err))
			continue
		}
		if ok {
			n++
		}
	}
	return n, errors.Join(errs...)
}
