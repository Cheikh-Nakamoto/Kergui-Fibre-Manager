// Package diagnostics is the hub's module for the app's error reports (issue
// #174, parent #173): households that cannot connect their box, and nobody
// knows why. The app reports each blocking failure on its own, before any
// sign-in (the « Connecter ma box » screen comes first), identified by its
// random installation id; the hub scrubs it, groups it by platform, stage
// and code, keeps it 90 days, and shows the groups to the back-office.
//
// It follows the hub's module convention: embedded migrations, a Config of
// dependencies, New and the route registrations. Its /diagnostics/v1 route
// carries no user token, so it is mounted outside the kernel's JWT behind
// its own per-address budget, like /releases/v1; the back-office routes are
// inside it.
//
// The app's route:
//
//	POST /diagnostics/v1/reports   a report → 202 {id, group}; 400 REPORT_INVALID, 429 REPORT_RATE_LIMITED
//
// A report carrying a valid licensing session (Authorization: Bearer kgs_…)
// keeps its account; without one, or with one refused, it is kept without.
// An installation sends at most MaxPerDay reports in 24 hours.
//
// The back-office's routes, platform administrators only:
//
//	GET  /api/v1/admin/diagnostics/groups?status=      the groups, last seen first, with their counts
//	GET  /api/v1/admin/diagnostics/groups/{id}         a group and its last 50 reports, journal included
//	POST /api/v1/admin/diagnostics/groups/{id}/status  {status, fixedInBuild?, note?, title?} → the group
//
// A group fixed in a build and reported again from that build or a later one
// is new again; the action log says so, and so does Notifier, as it says a
// group seen for the first time, at most once a day per group (SignalQuiet).
// WhatsAppAlerts is the Notifier the hub wires: the admins' WhatsApp (issue
// #176).
package diagnostics

import (
	"context"
	"embed"
	"log/slog"
	"net/http"
	"time"

	"github.com/agile-factory/kernel/platform/audit"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Migrations holds the module's tables and audit actions.
//
//go:embed migrations/*.sql
var Migrations embed.FS

const (
	// MaxPerDay is an installation's reports in 24 hours.
	MaxPerDay = 20
	// Keep is how long a report is kept. Its group stays, with its counts.
	Keep = 90 * 24 * time.Hour
	// PurgeEvery is how often Run erases the reports past Keep.
	PurgeEvery = time.Hour
	// SignalQuiet is how long after a signal its group is not signalled
	// again: the admins hear of a group at most once a day (issue #176).
	SignalQuiet = 24 * time.Hour
	// detailReports is how many of a group's reports its detail shows.
	detailReports = 50
	// maxGroups bounds the back-office's list.
	maxGroups = 500
)

// SignalKind is what an intake found worth telling the admins.
type SignalKind string

// The signals.
const (
	// SignalNewGroup is a group's first report.
	SignalNewGroup SignalKind = "new_group"
	// SignalRegression is a fixed group reported again from its fixed
	// build or a later one: it is new again.
	SignalRegression SignalKind = "regression"
)

// Signal is a group the intake opened or reopened, with the report that did.
type Signal struct {
	Kind   SignalKind
	Group  Group
	Report Report
}

// Notifier hears of the signals, once the report is stored, and of a group
// at most once in SignalQuiet. Its error is logged; it never fails the
// report.
type Notifier interface {
	Notify(ctx context.Context, s Signal) error
}

// Config wires the module.
type Config struct {
	Pool *pgxpool.Pool
	// Account resolves the licensing session a request may carry to its
	// account id: "" when there is none or it is refused, which is no
	// error. Nil (a hub without licensing) keeps every report without one.
	Account func(r *http.Request) string
	// Notifier hears of new groups and regressions; nil tells nobody.
	Notifier Notifier
	Audit    audit.EventLogger
	Logger   *slog.Logger
	Now      func() time.Time
}

// Module serves the routes.
type Module struct {
	cfg Config
}

// New wires the module.
func New(cfg Config) *Module {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Module{cfg: cfg}
}

func (m *Module) now() time.Time { return m.cfg.Now().UTC() }

// Run erases the reports past Keep until ctx ends: at once, then every
// PurgeEvery.
func (m *Module) Run(ctx context.Context) error {
	t := time.NewTicker(PurgeEvery)
	defer t.Stop()
	for {
		if _, err := m.Purge(ctx); err != nil && ctx.Err() == nil {
			m.warn("diagnostics: cannot erase the old error reports", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (m *Module) info(msg string, args ...any) {
	if m.cfg.Logger != nil {
		m.cfg.Logger.Info(msg, args...)
	}
}

func (m *Module) warn(msg string, args ...any) {
	if m.cfg.Logger != nil {
		m.cfg.Logger.Warn(msg, args...)
	}
}
