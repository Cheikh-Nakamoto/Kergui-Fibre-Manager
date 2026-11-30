// Package licensing is the hub module that sells the app's Pro tiers
// (RFC-006): accounts verified by a WhatsApp code, the 7-day trial, NabooPay
// passes and their webhook, Google Play Billing subscriptions and their
// real-time notifications, box transfers, the renewal reminders, and the
// Ed25519 entitlement token the app verifies offline.
//
// It follows the hub's module convention: embedded migrations, a Config of
// dependencies, New, RegisterRoutes, and a Run the composition root drives.
// Its routes carry their own authentication (a kgs_ session token,
// NabooPay's signature, or Pub/Sub's OIDC token), so they are mounted
// outside the kernel's JWT.
package licensing

import (
	"context"
	"crypto/ed25519"
	"embed"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/handler"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/infrastructure"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/signingkey"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Migrations holds the SQL this module owns.
//
//go:embed migrations/*.sql
var Migrations embed.FS

// DefaultSweepEvery is how often Run sends reminders and re-checks orders.
const DefaultSweepEvery = 10 * time.Minute

// Config captures what the module needs.
type Config struct {
	Pool *pgxpool.Pool
	// Sender carries the sign-in codes and the reminders: the alerts
	// module's notifier (whatsmeow, or the console in a pilot).
	Sender usecase.Sender
	// Gateway is NabooPay; nil turns checkouts off.
	Gateway port.PaymentGateway
	// SigningKey is required: without it there is no token to sell. It is
	// the active key; Rotation holds the others the hub publishes.
	SigningKey ed25519.PrivateKey
	Rotation   signingkey.Rotation
	// WebhookSecret authenticates NabooPay's webhook; empty turns it off.
	WebhookSecret string
	// ReturnURL is where NabooPay sends the payer back.
	ReturnURL string
	// BuyURL is the public purchase page the renewal reminders link to when
	// RenewURL is empty.
	BuyURL string
	// RenewURL is where the WhatsApp renewal reminders send the person to
	// renew (issue #99): the website's customer area in production.
	RenewURL string
	// Play is the Google Play Developer API; nil turns the Play channel
	// off (its routes answer 404). PlayPackage is the app's package name.
	Play        usecase.PlayVerifier
	PlayPackage string
	// PlayPush authenticates Pub/Sub's push of Play's notifications; nil
	// turns the notification webhook off.
	PlayPush usecase.PushVerifier
	// Identity signs a verified number in to its household on the kernel
	// as well (issue #41); nil keeps the licensing session alone.
	Identity usecase.Identity
	// Eraser deletes an account and everything the hub keeps for it, in one
	// transaction (#37); nil deletes this module's rows only.
	Eraser     usecase.AccountEraser
	SweepEvery time.Duration
	// TrialMarkKey keys the digests that keep, after an account is deleted,
	// that its number and box had the trial. It must not change between
	// deploys.
	TrialMarkKey []byte
	// PendingTTL is how long a NabooPay order may stay pending before it is
	// deleted at NabooPay and in the base (usecase.DefaultPendingTTL when
	// zero, never when negative).
	PendingTTL time.Duration
	Logger     *slog.Logger
	Now        func() time.Time
}

// Module is the self-contained licensing module.
type Module struct {
	Repo    *infrastructure.Repo
	Service *usecase.Service
	Handler *handler.Handler
	every   time.Duration
	ttl     time.Duration
	log     *slog.Logger
}

// purgeEvery is how often Run looks for orders pending past the TTL.
const purgeEvery = time.Minute

// New wires the module.
func New(cfg Config) (*Module, error) {
	if len(cfg.SigningKey) != ed25519.PrivateKeySize {
		return nil, errors.New("licensing: an Ed25519 signing key is required")
	}
	if cfg.Sender == nil {
		return nil, errors.New("licensing: a WhatsApp sender is required")
	}
	repo := infrastructure.New(cfg.Pool)
	repo.SetTrialMarkKey(cfg.TrialMarkKey)
	var log usecase.Logger
	if cfg.Logger != nil {
		log = cfg.Logger // a nil *slog.Logger in an interface would not be nil
	}
	svc := &usecase.Service{
		// The passes' catalogue (issue #162) is in the base too, edited
		// from the back-office.
		Store: repo, CatalogueStore: repo, Sender: cfg.Sender, Gateway: cfg.Gateway, SigningKey: cfg.SigningKey,
		NextKeys: cfg.Rotation.Next, RetiringKeys: cfg.Rotation.Retiring, RevokedKeyIDs: cfg.Rotation.Revoked,
		ReturnURL: cfg.ReturnURL, BuyURL: cfg.BuyURL, RenewURL: cfg.RenewURL, Play: cfg.Play, PlayPackage: cfg.PlayPackage, Identity: cfg.Identity, Eraser: cfg.Eraser, Now: cfg.Now, Log: log,
	}
	every := cfg.SweepEvery
	if every <= 0 {
		every = DefaultSweepEvery
	}
	ttl := cfg.PendingTTL
	if ttl == 0 {
		ttl = usecase.DefaultPendingTTL
	}
	return &Module{
		Repo: repo, Service: svc, every: every, ttl: ttl, log: cfg.Logger,
		Handler: &handler.Handler{Svc: svc, WebhookSecret: cfg.WebhookSecret, PlayPush: cfg.PlayPush, Log: log},
	}, nil
}

// RegisterRoutes mounts the /licensing/v1 routes.
func (m *Module) RegisterRoutes(mux *http.ServeMux) { m.Handler.RegisterRoutes(mux) }

// Sweep runs the background work once: the renewal reminders, then the
// NabooPay orders whose webhook never came.
func (m *Module) Sweep(ctx context.Context) error {
	sent, rerr := m.Service.SendReminders(ctx)
	credited, perr := m.Service.SettlePending(ctx)
	if m.log != nil && (sent > 0 || credited > 0) {
		m.log.Info("licensing: sweep", "reminders", sent, "credited", credited)
	}
	return errors.Join(rerr, perr)
}

// Purge deletes, once, the NabooPay orders pending for longer than the TTL.
func (m *Module) Purge(ctx context.Context) error {
	n, err := m.Service.PurgeStalePending(ctx, m.ttl)
	if m.log != nil && n > 0 {
		m.log.Info("licensing: stale orders deleted", "count", n, "ttl", m.ttl.String())
	}
	return err
}

// Run sweeps on a ticker until ctx ends, and every minute deletes the
// orders pending past the TTL. A failed round is logged and the next one
// retries: nothing it does is lost by waiting.
func (m *Module) Run(ctx context.Context) error {
	t := time.NewTicker(m.every)
	defer t.Stop()
	p := time.NewTicker(purgeEvery)
	defer p.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := m.Sweep(ctx); err != nil && ctx.Err() == nil && m.log != nil {
				m.log.Warn("licensing: sweep failed", "error", err)
			}
		case <-p.C:
			if m.ttl <= 0 {
				continue
			}
			if err := m.Purge(ctx); err != nil && ctx.Err() == nil && m.log != nil {
				m.log.Warn("licensing: stale order purge failed", "error", err)
			}
		}
	}
}
