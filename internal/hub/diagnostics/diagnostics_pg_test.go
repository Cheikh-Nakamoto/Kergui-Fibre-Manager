package diagnostics

// The intake's signals on Postgres: `make hub-test` and CI set
// KERGUI_HUB_TEST_DATABASE_URL. The database is shared and never reset, so
// every test reports its own codes.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	kernelauth "github.com/agile-factory/kernel/kernel/auth"
	"github.com/agile-factory/kernel/kernel/events"
	"github.com/agile-factory/kernel/kernel/migrator"
	"github.com/agile-factory/kernel/platform/audit"
	auditdomain "github.com/agile-factory/kernel/platform/audit/domain"
	"github.com/agile-factory/kernel/platform/auth"
	"github.com/agile-factory/kernel/platform/membership"
	"github.com/agile-factory/kernel/platform/tenant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing"
)

const testDatabaseEnv = "KERGUI_HUB_TEST_DATABASE_URL"

// signals is a Notifier that keeps what it heard.
type signals struct {
	mu  sync.Mutex
	got []Signal
	err error
}

func (s *signals) Notify(_ context.Context, sig Signal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, sig)
	return s.err
}

func (s *signals) take() []Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.got
	s.got = nil
	return out
}

// actions is the action log.
type actions struct {
	mu    sync.Mutex
	lines []audit.LogEventParams
}

func (a *actions) Execute(_ context.Context, p audit.LogEventParams) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines = append(a.lines, p)
}

func (a *actions) of(kind auditdomain.AuditAction) []audit.LogEventParams {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []audit.LogEventParams
	for _, l := range a.lines {
		if l.Action == kind {
			out = append(out, l)
		}
	}
	return out
}

type pgWorld struct {
	m       *Module
	signals *signals
	log     *actions
	now     time.Time
	run     string
}

func newPGWorld(t *testing.T) *pgWorld {
	t.Helper()
	dsn := os.Getenv(testDatabaseEnv)
	if dsn == "" {
		t.Skipf("%s not set: skipping the Postgres integration test", testDatabaseEnv)
	}
	// The hub's own order (internal/hub/app), down to what this module needs:
	// the audit_action enum and the licensing accounts.
	if err := migrator.Run(dsn, []migrator.Source{
		{Name: "events", FS: events.Migrations, Path: "migrations"},
		{Name: "tenant", FS: tenant.Migrations, Path: "migrations"},
		{Name: "auth", FS: auth.Migrations, Path: "migrations"},
		{Name: "membership", FS: membership.Migrations, Path: "migrations"},
		{Name: "audit", FS: audit.Migrations, Path: "migrations"},
		{Name: "hub_licensing", FS: licensing.Migrations, Path: "migrations"},
		{Name: "hub_diagnostics", FS: Migrations, Path: "migrations"},
	}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	w := &pgWorld{signals: &signals{}, log: &actions{}, now: time.Now().UTC().Truncate(time.Second), run: strings.ToUpper(hex.EncodeToString(b))}
	w.m = New(Config{Pool: pool, Notifier: w.signals, Audit: w.log, Now: func() time.Time { return w.now }})
	return w
}

// submit sends a report of code from build, as the app does.
func (w *pgWorld) submit(t *testing.T, install, code string, build int64) (Report, Group) {
	t.Helper()
	s := validSubmission()
	s.InstallationID, s.Code, s.App.Build = install+"-"+w.run, code, build
	r, g, err := w.m.Submit(context.Background(), s, "")
	if err != nil {
		t.Fatal(err)
	}
	return r, g
}

func TestPostgres_TheIntakeSignalsANewGroupAndARegression(t *testing.T) {
	w := newPGWorld(t)
	code := "PG_SIGNAL_" + w.run
	admin := kernelauth.WithUserID(context.Background(), uuid.NewString())

	// A group's first report is a signal; its second is not.
	first, g := w.submit(t, "install-a", code, 38)
	got := w.signals.take()
	if len(got) != 1 || got[0].Kind != SignalNewGroup || got[0].Group.ID != g.ID || got[0].Report.ID != first.ID ||
		got[0].Group.Title != "reach · "+code {
		t.Fatalf("first report: signals %+v", got)
	}
	w.submit(t, "install-b", code, 38)
	if got := w.signals.take(); len(got) != 0 {
		t.Fatalf("second report: signals %+v", got)
	}

	// Fixed in build 40: a report from 39 says nothing, one from 41 is a
	// regression, told and audited without an actor.
	if _, err := w.m.SetStatus(admin, g.ID, Change{Status: StatusFixed, FixedInBuild: 40}); err != nil {
		t.Fatal(err)
	}
	if set := w.log.of(actionlog.KindErrorGroupStatusSet); len(set) != 1 || set[0].ActorID == "" || set[0].TargetID != g.ID {
		t.Fatalf("status set in the log: %+v", set)
	}
	w.submit(t, "install-a", code, 39)
	if got := w.signals.take(); len(got) != 0 {
		t.Fatalf("a report from build 39: signals %+v", got)
	}
	// A day after the first signal, so the group may be told again.
	w.now = w.now.Add(SignalQuiet)
	back, _ := w.submit(t, "install-b", code, 41)
	got = w.signals.take()
	if len(got) != 1 || got[0].Kind != SignalRegression || got[0].Group.Status != StatusNew || got[0].Report.ID != back.ID {
		t.Fatalf("a report from build 41: signals %+v", got)
	}
	regressed := w.log.of(actionlog.KindErrorGroupRegressed)
	if len(regressed) != 1 || regressed[0].ActorID != "" || regressed[0].TargetID != g.ID || regressed[0].Metadata["build"] != int64(41) {
		t.Fatalf("regression in the log: %+v", regressed)
	}

	// Ignored, it stays ignored, and says nothing.
	if _, err := w.m.SetStatus(admin, g.ID, Change{Status: StatusIgnored}); err != nil {
		t.Fatal(err)
	}
	w.submit(t, "install-a", code, 42)
	if got := w.signals.take(); len(got) != 0 {
		t.Fatalf("an ignored group: signals %+v", got)
	}
	if g, _, err := w.m.Group(context.Background(), g.ID); err != nil || g.Status != StatusIgnored || g.Reports != 5 || g.Phones != 2 {
		t.Fatalf("the group = %+v, %v", g, err)
	}
}

func TestPostgres_ANotifierFailureDoesNotLoseTheReport(t *testing.T) {
	w := newPGWorld(t)
	w.signals.err = errors.New("whatsapp is down")
	r, g := w.submit(t, "install-a", "PG_NOTIFY_DOWN_"+w.run, 38)
	if r.ID == "" || g.ID == "" {
		t.Fatalf("report %+v in group %+v", r, g)
	}
	if _, reports, err := w.m.Group(context.Background(), g.ID); err != nil || len(reports) != 1 {
		t.Fatalf("stored: %d reports, %v", len(reports), err)
	}
}

func TestPostgres_TheAdminsHearOfAGroupOnWhatsAppAtMostOnceADay(t *testing.T) {
	w := newPGWorld(t)
	q := &queue{}
	w.m.cfg.Notifier = &WhatsAppAlerts{
		Admins:     func(context.Context) ([]string, error) { return admins, nil },
		Queue:      q,
		BackOffice: backOffice,
		Now:        func() time.Time { return w.now },
	}
	code := "PG_WHATSAPP_" + w.run
	admin := kernelauth.WithUserID(context.Background(), uuid.NewString())
	texts := func(when string, want int) []string {
		t.Helper()
		sent := q.take()
		if len(sent) != want {
			t.Fatalf("%s: %d texts queued, want %d: %+v", when, len(sent), want, sent)
		}
		var out []string
		for i, d := range sent {
			if d.Phone != alertsdomain.Phone(admins[i]) || d.Text != sent[0].Text || d.Ref != sent[0].Ref {
				t.Fatalf("%s: text %d = %+v", when, i, d)
			}
			out = append(out, d.Text)
		}
		return out
	}

	// A new group: one text per admin, with the group's page.
	_, g := w.submit(t, "install-a", code, 38)
	if got := texts("a new group", len(admins)); got[0] != "Nouvelle erreur Kergui : reach · "+code+" · build 38 · OPPO CPH2307. "+
		"https://kergui.click/admin/erreurs/"+g.ID {
		t.Fatalf("a new group: %q", got[0])
	}

	// The same group from another phone: nothing.
	w.submit(t, "install-b", code, 38)
	texts("a second report", 0)

	// Fixed in build 40, back from 41 an hour later: the regression is in
	// the action log, but the admins heard of the group less than a day ago.
	w.now = w.now.Add(time.Hour)
	if _, err := w.m.SetStatus(admin, g.ID, Change{Status: StatusFixed, FixedInBuild: 40}); err != nil {
		t.Fatal(err)
	}
	w.submit(t, "install-a", code, 41)
	texts("a regression within the day", 0)
	if n := len(w.log.of(actionlog.KindErrorGroupRegressed)); n != 1 {
		t.Fatalf("the quiet regression: %d in the action log", n)
	}

	// Fixed again in 42, back from 42 a day after the first text: told.
	w.now = w.now.Add(SignalQuiet)
	if _, err := w.m.SetStatus(admin, g.ID, Change{Status: StatusFixed, FixedInBuild: 42}); err != nil {
		t.Fatal(err)
	}
	w.submit(t, "install-b", code, 42)
	if got := texts("a regression a day later", len(admins)); got[0] != "Erreur revenue après correction (build 42) : reach · "+code+". "+
		"https://kergui.click/admin/erreurs/"+g.ID {
		t.Fatalf("a regression: %q", got[0])
	}

	// Ignored: a day later still, a report from any build tells nobody.
	w.now = w.now.Add(SignalQuiet)
	if _, err := w.m.SetStatus(admin, g.ID, Change{Status: StatusIgnored}); err != nil {
		t.Fatal(err)
	}
	w.submit(t, "install-a", code, 43)
	texts("an ignored group", 0)
}
