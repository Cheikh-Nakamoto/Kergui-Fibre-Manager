// Package memstore is an in-memory usecase.Store for the licensing module's
// unit and handler tests. It mirrors the Postgres repository's contract,
// including the unique constraints the use cases rely on, but has no
// rollback: a failed InAccount keeps what it wrote before failing.
package memstore

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

type subKey struct {
	a domain.AccountID
	b domain.BoxID
}

type payKey struct{ provider, ref string }

// Store is the in-memory store. The zero value is not usable; call New.
type Store struct {
	tx sync.Mutex // InAccount: one account write at a time (coarser than Postgres)
	mu sync.Mutex // the maps

	accounts   map[domain.AccountID]usecase.Account
	challenges []usecase.Challenge
	sessions   map[string]usecase.Session
	subs       map[subKey]domain.Subscription
	trials     []usecase.Trial
	marks      map[string]bool // "phone:…" / "box:…" of deleted accounts' trials
	transfers  []usecase.Transfer
	payments   map[payKey]usecase.Payment
	play       []usecase.PlayBinding // in binding order
	// Reminders is the log of claimed reminders, in order.
	Reminders []ReminderLog
}

// ReminderLog is one renewal reminder: an end date's step, and what each
// channel did.
type ReminderLog struct {
	Account    domain.AccountID
	BoxID      domain.BoxID
	ExpiresAt  time.Time
	Step       domain.ReminderStep
	SentAt     time.Time
	WhatsApp   usecase.ReminderStatus
	Tries      int
	Push       usecase.ReminderStatus
	PushPhones int
	PushSent   int
	Note       string
}

func (l ReminderLog) is(sub domain.Subscription, step domain.ReminderStep) bool {
	return l.Account == sub.Account && l.BoxID == sub.BoxID && l.ExpiresAt.Equal(sub.ExpiresAt) && l.Step == step
}

var _ usecase.Store = (*Store)(nil)

// New returns an empty store.
func New() *Store {
	return &Store{
		accounts: map[domain.AccountID]usecase.Account{},
		sessions: map[string]usecase.Session{},
		subs:     map[subKey]domain.Subscription{},
		payments: map[payKey]usecase.Payment{},
		marks:    map[string]bool{},
	}
}

func (s *Store) InAccount(ctx context.Context, id domain.AccountID, fn func(context.Context) error) error {
	if _, err := s.AccountByID(ctx, id); err != nil {
		return err
	}
	s.tx.Lock()
	defer s.tx.Unlock()
	return fn(ctx)
}

func (s *Store) EnsureAccount(_ context.Context, a usecase.Account) (usecase.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.accounts {
		if got.Phone == a.Phone {
			return got, nil
		}
	}
	s.accounts[a.ID] = a
	return a, nil
}

func (s *Store) AccountByID(_ context.Context, id domain.AccountID) (usecase.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[id]
	if !ok {
		return usecase.Account{}, usecase.ErrNotFound
	}
	return a, nil
}

func (s *Store) AccountByPhone(_ context.Context, p domain.Phone) (usecase.Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		if a.Phone == p {
			return a, nil
		}
	}
	return usecase.Account{}, usecase.ErrNotFound
}

func (s *Store) CreateChallenge(_ context.Context, c usecase.Challenge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.challenges = append(s.challenges, c)
	return nil
}

func (s *Store) ChallengesSince(_ context.Context, p domain.Phone, since time.Time) (int, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, latest := 0, time.Time{}
	for _, c := range s.challenges {
		if c.Phone == p && !c.CreatedAt.Before(since) {
			n++
			if c.CreatedAt.After(latest) {
				latest = c.CreatedAt
			}
		}
	}
	return n, latest, nil
}

func (s *Store) LatestChallenge(_ context.Context, p domain.Phone) (usecase.Challenge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.challenges) - 1; i >= 0; i-- {
		if s.challenges[i].Phone == p {
			return s.challenges[i], nil
		}
	}
	return usecase.Challenge{}, usecase.ErrNotFound
}

func (s *Store) challenge(id string) *usecase.Challenge {
	for i := range s.challenges {
		if s.challenges[i].ID == id {
			return &s.challenges[i]
		}
	}
	return nil
}

func (s *Store) AddAttempt(_ context.Context, id string, max int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.challenge(id)
	if c == nil || c.Attempts >= max {
		return false, nil
	}
	c.Attempts++
	return true, nil
}

func (s *Store) ConsumeChallenge(_ context.Context, id string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.challenge(id)
	if c == nil || c.ConsumedAt != nil {
		return false, nil
	}
	c.ConsumedAt = &at
	return true, nil
}

func (s *Store) CreateSession(_ context.Context, hash []byte, sess usecase.Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[string(hash)] = sess
	return nil
}

// SessionCount is how many sessions were ever created (tests).
func (s *Store) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}

func (s *Store) SessionByHash(_ context.Context, hash []byte) (usecase.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[string(hash)]
	if !ok {
		return usecase.Session{}, usecase.ErrNotFound
	}
	return sess, nil
}

func (s *Store) RevokeSession(_ context.Context, hash []byte, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[string(hash)]
	if !ok {
		return usecase.ErrNotFound
	}
	if sess.RevokedAt == nil {
		sess.RevokedAt = &at
	}
	s.sessions[string(hash)] = sess
	return nil
}

func (s *Store) RevokeAccountSessions(_ context.Context, a domain.AccountID, at time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for h, sess := range s.sessions {
		if sess.Account == a && sess.RevokedAt == nil && at.Before(sess.ExpiresAt) {
			sess.RevokedAt = &at
			s.sessions[h] = sess
			n++
		}
	}
	return n, nil
}

func (s *Store) Subscription(_ context.Context, a domain.AccountID, b domain.BoxID) (domain.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[subKey{a, b}]
	if !ok {
		return domain.Subscription{}, usecase.ErrNotFound
	}
	return sub, nil
}

// SaveCorrection is SaveSubscription: this store keeps no renewal ledger.
func (s *Store) SaveCorrection(ctx context.Context, sub domain.Subscription) error {
	return s.SaveSubscription(ctx, sub)
}

func (s *Store) SaveSubscription(_ context.Context, sub domain.Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[subKey{sub.Account, sub.BoxID}] = sub
	return nil
}

func (s *Store) DeleteSubscription(_ context.Context, a domain.AccountID, b domain.BoxID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subs, subKey{a, b})
	return nil
}

func (s *Store) ListSubscriptions(_ context.Context, a domain.AccountID) ([]domain.Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.Subscription
	for k, sub := range s.subs {
		if k.a == a {
			out = append(out, sub)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].BoxID < out[j].BoxID })
	return out, nil
}

func (s *Store) TrialUsed(_ context.Context, p domain.Phone, b domain.BoxID) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	phone := s.marks["phone:"+string(p)]
	box := b != "" && s.marks["box:"+string(b)]
	for _, t := range s.trials {
		phone = phone || t.Phone == p
		box = box || (b != "" && t.BoxID == b)
	}
	return phone, box, nil
}

func (s *Store) RecordTrial(_ context.Context, t usecase.Trial) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.trials {
		// Like Postgres's UNIQUE (box_id): pending trials (no box) never clash.
		if got.Phone == t.Phone || (t.BoxID != "" && got.BoxID == t.BoxID) {
			return usecase.ErrTrialRace
		}
	}
	if t.RequestedAt.IsZero() {
		t.RequestedAt = t.StartedAt
	}
	s.trials = append(s.trials, t)
	return nil
}

func (s *Store) PendingTrial(_ context.Context, a domain.AccountID) (usecase.Trial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.trials {
		if t.Account == a && t.Pending() {
			return t, nil
		}
	}
	return usecase.Trial{}, usecase.ErrNotFound
}

func (s *Store) AccountTrial(_ context.Context, a domain.AccountID) (usecase.Trial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.trials) - 1; i >= 0; i-- {
		if s.trials[i].Account == a {
			return s.trials[i], nil
		}
	}
	return usecase.Trial{}, usecase.ErrNotFound
}

func (s *Store) BindTrial(_ context.Context, p domain.Phone, b domain.BoxID, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.trials {
		if t.BoxID == b {
			return usecase.ErrTrialRace
		}
	}
	for i, t := range s.trials {
		if t.Phone == p && t.Pending() {
			s.trials[i].BoxID, s.trials[i].StartedAt = b, at
			return nil
		}
	}
	return usecase.ErrNotFound
}

func (s *Store) TransfersSince(_ context.Context, a domain.AccountID, since time.Time) ([]time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []time.Time
	for _, t := range s.transfers {
		if t.Account == a && !t.At.Before(since) {
			out = append(out, t.At)
		}
	}
	return out, nil
}

func (s *Store) RecordTransfer(_ context.Context, t usecase.Transfer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transfers = append(s.transfers, t)
	return nil
}

// Transfers returns the transfer log.
func (s *Store) Transfers() []usecase.Transfer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]usecase.Transfer(nil), s.transfers...)
}

func (s *Store) CreatePayment(_ context.Context, p usecase.Payment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := payKey{p.Provider, p.Reference}
	if _, ok := s.payments[k]; ok {
		return usecase.ErrPaymentMismatch
	}
	s.payments[k] = p
	return nil
}

func (s *Store) PaymentByRef(_ context.Context, provider, ref string) (usecase.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.payments[payKey{provider, ref}]
	if !ok {
		return usecase.Payment{}, usecase.ErrNotFound
	}
	return p, nil
}

func (s *Store) SetPaymentStatus(_ context.Context, id string, st usecase.PaymentStatus, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.payments {
		if p.ID == id {
			p.Status = st
			if st == usecase.PaymentCredited {
				p.CreditedAt = &at
			}
			s.payments[k] = p
			return nil
		}
	}
	return usecase.ErrNotFound
}

func (s *Store) AccountPayments(_ context.Context, a domain.AccountID, limit int) ([]usecase.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []usecase.Payment
	for _, p := range s.payments {
		if p.Account == a {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) WaitingPasses(_ context.Context, a domain.AccountID) ([]usecase.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []usecase.Payment
	for _, p := range s.payments {
		if p.Account == a && p.BoxID == "" && p.Status == usecase.PaymentCredited {
			out = append(out, p)
		}
	}
	at := func(p usecase.Payment) time.Time {
		if p.CreditedAt != nil {
			return *p.CreditedAt
		}
		return p.CreatedAt
	}
	sort.Slice(out, func(i, j int) bool { return at(out[i]).Before(at(out[j])) })
	return out, nil
}

func (s *Store) BindPayment(_ context.Context, id string, b domain.BoxID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.payments {
		if p.ID == id && p.BoxID == "" {
			p.BoxID = b
			s.payments[k] = p
			return nil
		}
	}
	return usecase.ErrNotFound
}

func (s *Store) PendingPayments(_ context.Context, provider string, since time.Time, limit int) ([]usecase.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []usecase.Payment
	for _, p := range s.payments {
		if p.Provider == provider && p.Status == usecase.PaymentPending && !p.CreatedAt.Before(since) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) StalePendingPayments(_ context.Context, provider string, before time.Time, limit int) ([]usecase.Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []usecase.Payment
	for _, p := range s.payments {
		if p.Provider == provider && p.Status == usecase.PaymentPending && p.CreatedAt.Before(before) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) DeletePendingPayment(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, p := range s.payments {
		if p.ID == id && p.Status == usecase.PaymentPending {
			delete(s.payments, k)
			return nil
		}
	}
	return usecase.ErrNotFound
}

func (s *Store) reminderLog(sub domain.Subscription, step domain.ReminderStep) int {
	for i, l := range s.Reminders {
		if l.is(sub, step) {
			return i
		}
	}
	return -1
}

func (s *Store) DueReminders(_ context.Context, q usecase.ReminderQuery, limit int) ([]usecase.DueReminder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []usecase.DueReminder
	for _, sub := range s.subs {
		if !sub.Remindable() || sub.ExpiresAt.Before(q.DayStart) || sub.ExpiresAt.After(q.Until) {
			continue
		}
		step := domain.ReminderBefore
		if sub.ExpiresAt.Before(q.DayEnd) {
			step = domain.ReminderDay
		}
		d := usecase.DueReminder{Sub: sub, Step: step}
		if i := s.reminderLog(sub, step); i >= 0 {
			l := s.Reminders[i]
			if l.WhatsApp != usecase.ReminderFailed || l.Tries >= q.Tries {
				continue
			}
			d.Retry = true
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sub.ExpiresAt.Before(out[j].Sub.ExpiresAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) ClaimReminder(_ context.Context, d usecase.DueReminder, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.subs[subKey{d.Sub.Account, d.Sub.BoxID}]
	if !ok || !cur.ExpiresAt.Equal(d.Sub.ExpiresAt) {
		return false, nil
	}
	i := s.reminderLog(d.Sub, d.Step)
	if d.Retry {
		if i < 0 || s.Reminders[i].WhatsApp != usecase.ReminderFailed || s.Reminders[i].Tries >= domain.ReminderTries {
			return false, nil
		}
		s.Reminders[i].WhatsApp = usecase.ReminderSending
		s.Reminders[i].Tries++
		return true, nil
	}
	if i >= 0 {
		return false, nil
	}
	s.Reminders = append(s.Reminders, ReminderLog{
		Account: d.Sub.Account, BoxID: d.Sub.BoxID, ExpiresAt: d.Sub.ExpiresAt, Step: d.Step, SentAt: at,
		WhatsApp: usecase.ReminderSending, Tries: 1, Push: usecase.ReminderSending,
	})
	return true, nil
}

func (s *Store) RecordReminder(_ context.Context, d usecase.DueReminder, o usecase.ReminderOutcome) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.reminderLog(d.Sub, d.Step)
	if i < 0 {
		return usecase.ErrNotFound
	}
	l := &s.Reminders[i]
	l.WhatsApp, l.Note = o.WhatsApp, o.Note
	if o.Push != "" {
		l.Push, l.PushPhones, l.PushSent = o.Push, o.PushPhones, o.PushSent
	}
	return nil
}

// --- Google Play --------------------------------------------------------------

func (s *Store) BindPlayPurchase(_ context.Context, b usecase.PlayBinding) (usecase.PlayBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.play {
		if got.Token == b.Token {
			return got, nil
		}
	}
	s.play = append(s.play, b)
	return b, nil
}

func (s *Store) PlayBinding(_ context.Context, token string) (usecase.PlayBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.play {
		if got.Token == token {
			return got, nil
		}
	}
	return usecase.PlayBinding{}, usecase.ErrNotFound
}

func (s *Store) LatestPlayBinding(_ context.Context, a domain.AccountID, b domain.BoxID) (usecase.PlayBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.play) - 1; i >= 0; i-- {
		if s.play[i].Account == a && s.play[i].BoxID == b {
			return s.play[i], nil
		}
	}
	return usecase.PlayBinding{}, usecase.ErrNotFound
}

func (s *Store) RebindPlayPurchases(_ context.Context, a domain.AccountID, from, to domain.BoxID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.play {
		if s.play[i].Account == a && s.play[i].BoxID == from {
			s.play[i].BoxID = to
		}
	}
	return nil
}

func (s *Store) DeleteAccount(_ context.Context, a usecase.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.accounts[a.ID]; !ok {
		return usecase.ErrNotFound
	}
	delete(s.accounts, a.ID)
	s.challenges = slices.DeleteFunc(s.challenges, func(c usecase.Challenge) bool { return c.Phone == a.Phone })
	for h, sess := range s.sessions {
		if sess.Account == a.ID {
			delete(s.sessions, h)
		}
	}
	for k := range s.subs {
		if k.a == a.ID {
			delete(s.subs, k)
		}
	}
	for _, t := range s.trials {
		if t.Account == a.ID {
			s.marks["phone:"+string(t.Phone)] = true
			if t.BoxID != "" {
				s.marks["box:"+string(t.BoxID)] = true
			}
		}
	}
	s.trials = slices.DeleteFunc(s.trials, func(t usecase.Trial) bool { return t.Account == a.ID })
	s.transfers = slices.DeleteFunc(s.transfers, func(t usecase.Transfer) bool { return t.Account == a.ID })
	for k, p := range s.payments {
		if p.Account == a.ID {
			delete(s.payments, k)
		}
	}
	s.play = slices.DeleteFunc(s.play, func(b usecase.PlayBinding) bool { return b.Account == a.ID })
	s.Reminders = slices.DeleteFunc(s.Reminders, func(r ReminderLog) bool { return r.Account == a.ID })
	return nil
}
