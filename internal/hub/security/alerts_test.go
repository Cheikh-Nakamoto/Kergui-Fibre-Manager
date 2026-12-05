package security

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/messages"
)

type fakeQueue struct {
	mu   sync.Mutex
	sent []messages.Direct
	err  error
}

func (q *fakeQueue) EnqueueWhatsApp(_ context.Context, d messages.Direct) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.err != nil {
		return q.err
	}
	q.sent = append(q.sent, d)
	return nil
}

func (q *fakeQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.sent)
}

func (q *fakeQueue) last() messages.Direct {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.sent[len(q.sent)-1]
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock                   { return &clock{t: time.Date(2026, 12, 5, 14, 7, 0, 0, time.UTC)} }
func admins(n ...string) func(context.Context) ([]string, error) {
	return func(context.Context) ([]string, error) { return n, nil }
}

func newAlerts(t *testing.T) (*Alerts, *fakeQueue, *clock, *bytes.Buffer) {
	t.Helper()
	q := &fakeQueue{}
	c := newClock()
	buf := &bytes.Buffer{}
	a := &Alerts{
		Cfg:    DefaultConfig(),
		Admins: admins("+221771234567", "+221781234567"),
		Queue:  q,
		Log:    slog.New(slog.NewTextHandler(buf, nil)),
		Now:    c.now,
	}
	return a, q, c, buf
}

var ctx = context.Background()

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	if !c.Enabled || c.LoginQuiet != 12*time.Hour || c.FailedThreshold != 5 || c.FailedWindow != 10*time.Minute ||
		c.BlockedThreshold != 100 || c.BlockedWindow != 5*time.Minute || c.DeniedThreshold != 20 ||
		c.DeniedWindow != 10*time.Minute || c.KindQuiet != 30*time.Minute || c.MaxPerDay != 20 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
}

func TestLoginSucceededTellsEachAdminOnce(t *testing.T) {
	a, q, c, _ := newAlerts(t)
	a.LoginSucceeded(ctx, "owner@kergui.sn", "41.82.1.2")
	if q.count() != 2 {
		t.Fatalf("want one message per admin (2), got %d", q.count())
	}
	want := "Kergui hub, sécurité : connexion au back-office avec owner@kergui.sn, depuis 41.82.1.2, à 14:07. Si ce n'est pas toi, change le mot de passe tout de suite."
	for _, d := range q.sent {
		if d.Text != want {
			t.Fatalf("text:\n got %q\nwant %q", d.Text, want)
		}
		if !strings.HasPrefix(d.Ref, "security:login:") || strings.Contains(d.Ref, "owner") || strings.Contains(d.Ref, "41.82") {
			t.Fatalf("ref must be a hash, got %q", d.Ref)
		}
	}
	if q.sent[0].Phone != "+221771234567" || q.sent[1].Phone != "+221781234567" {
		t.Fatalf("phones: %v %v", q.sent[0].Phone, q.sent[1].Phone)
	}

	c.advance(11 * time.Hour)
	a.LoginSucceeded(ctx, "owner@kergui.sn", "41.82.1.2")
	if q.count() != 2 {
		t.Fatalf("same account+IP within 12 h must be quiet, got %d", q.count())
	}
	a.LoginSucceeded(ctx, "owner@kergui.sn", "197.1.1.1")
	if q.count() != 4 {
		t.Fatalf("another IP must be told, got %d", q.count())
	}
	c.advance(time.Hour + time.Minute)
	a.LoginSucceeded(ctx, "owner@kergui.sn", "41.82.1.2")
	if q.count() != 6 {
		t.Fatalf("after 12 h the same account+IP is told again, got %d", q.count())
	}
}

func TestLoginAccountSanitized(t *testing.T) {
	a, q, _, _ := newAlerts(t)
	a.LoginSucceeded(ctx, "evil\n‮@x.sn\r"+strings.Repeat("a", 200), "1.2.3.4")
	txt := q.last().Text
	if strings.ContainsAny(txt, "\n\r‮") {
		t.Fatalf("control chars kept: %q", txt)
	}
	if strings.Contains(txt, strings.Repeat("a", 100)) {
		t.Fatalf("account not capped: %q", txt)
	}
}

func TestFailedLoginsThresholdAndQuiet(t *testing.T) {
	a, q, c, _ := newAlerts(t)
	for i := 0; i < 4; i++ {
		a.LoginFailed(ctx, fmt.Sprintf("victim%d@mail.com", i%2), "10.0.0.1")
		c.advance(time.Minute)
	}
	if q.count() != 0 {
		t.Fatalf("4 failures must stay quiet, got %d", q.count())
	}
	a.LoginFailed(ctx, "victim9@mail.com", "10.0.0.2")
	if q.count() != 2 {
		t.Fatalf("5th failure must tell each admin, got %d", q.count())
	}
	want := "Kergui hub, sécurité : 5 mots de passe faux au back-office en 4 min (3 comptes essayés ; IP : 10.0.0.1, 10.0.0.2)."
	if got := q.last().Text; got != want {
		t.Fatalf("text:\n got %q\nwant %q", got, want)
	}
	for _, d := range q.sent {
		if strings.Contains(d.Text, "@") || strings.Contains(d.Text, "victim") {
			t.Fatalf("failed message leaks a tried e-mail: %q", d.Text)
		}
	}
	if !strings.HasPrefix(q.last().Ref, "security:failed-login:") {
		t.Fatalf("ref %q", q.last().Ref)
	}

	// More failures within 30 minutes: nothing.
	for i := 0; i < 12; i++ {
		c.advance(time.Minute)
		a.LoginFailed(ctx, "x@y.z", "10.0.0.3")
	}
	if q.count() != 2 {
		t.Fatalf("failures within the quiet period must stay quiet, got %d", q.count())
	}

	// After 30 minutes, the next threshold tells all failures since the
	// previous message.
	c.advance(20 * time.Minute) // 32 min after the first message
	for i := 0; i < 5; i++ {
		a.LoginFailed(ctx, "x@y.z", "10.0.0.3")
	}
	if q.count() != 4 {
		t.Fatalf("threshold after the quiet period must tell, got %d", q.count())
	}
	want = "Kergui hub, sécurité : 17 mots de passe faux au back-office en 31 min (1 compte essayé ; IP : 10.0.0.3)."
	if got := q.last().Text; got != want {
		t.Fatalf("text:\n got %q\nwant %q", got, want)
	}
	if q.sent[0].Ref == q.sent[2].Ref {
		t.Fatalf("refs must be unique per alert")
	}
}

func TestFailedLoginsOutsideWindowDoNotAdd(t *testing.T) {
	a, q, c, _ := newAlerts(t)
	for i := 0; i < 4; i++ {
		a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
		c.advance(3 * time.Minute)
	}
	c.advance(time.Hour)
	a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
	if q.count() != 0 {
		t.Fatalf("failures spread out of the window must not alert, got %d", q.count())
	}
}

func TestFailedIPListCapped(t *testing.T) {
	a, q, _, _ := newAlerts(t)
	a.Cfg.FailedThreshold = 8
	for i := 0; i < 8; i++ {
		a.LoginFailed(ctx, "a@b.c", fmt.Sprintf("10.0.0.%d", i))
	}
	txt := q.last().Text
	if n := strings.Count(txt, "10.0.0."); n != 5 {
		t.Fatalf("want 5 IPs listed, got %d: %q", n, txt)
	}
	if !strings.Contains(txt, "et 3 autres") {
		t.Fatalf("want the rest counted: %q", txt)
	}
}

func TestBlockedThreshold(t *testing.T) {
	a, q, c, _ := newAlerts(t)
	for i := 0; i < 99; i++ {
		ip := "9.9.9.9"
		switch {
		case i%10 == 0:
			ip = "8.8.8.8"
		case i%25 == 1:
			ip = "7.7.7.7"
		}
		route := "/api/v1/auth/"
		if i%3 == 0 {
			route = "/relay/v1/pair/redeem"
		}
		a.Blocked(ctx, ip, route)
		if i%33 == 32 {
			c.advance(time.Minute)
		}
	}
	if q.count() != 0 {
		t.Fatalf("99 blocked must stay quiet, got %d", q.count())
	}
	a.Blocked(ctx, "1.2.3.4", "/whatsapp/v1/")
	if q.count() != 2 {
		t.Fatalf("100th blocked must tell each admin, got %d", q.count())
	}
	want := "Kergui hub, sécurité : 100 requêtes bloquées en 3 min (IP : 9.9.9.9, 8.8.8.8, 7.7.7.7 ; routes : /api/v1/auth/, /relay/v1/pair/redeem, /whatsapp/v1/)."
	if got := q.last().Text; got != want {
		t.Fatalf("text:\n got %q\nwant %q", got, want)
	}
}

func TestDeniedThreshold(t *testing.T) {
	a, q, c, _ := newAlerts(t)
	for i := 0; i < 19; i++ {
		a.Denied(ctx, "5.5.5.5")
		c.advance(10 * time.Second)
	}
	if q.count() != 0 {
		t.Fatalf("19 denied must stay quiet, got %d", q.count())
	}
	a.Denied(ctx, "6.6.6.6")
	if q.count() != 2 {
		t.Fatalf("20th denied must tell, got %d", q.count())
	}
	want := "Kergui hub, sécurité : 20 accès refusés au relais ou au webhook WhatsApp en 3 min (IP : 5.5.5.5, 6.6.6.6)."
	if got := q.last().Text; got != want {
		t.Fatalf("text:\n got %q\nwant %q", got, want)
	}
}

func TestDailyCap(t *testing.T) {
	a, q, c, buf := newAlerts(t)
	a.Admins = admins("+221771234567")
	for i := 0; i < 25; i++ {
		a.LoginSucceeded(ctx, "owner@kergui.sn", fmt.Sprintf("10.1.0.%d", i))
		c.advance(time.Minute)
	}
	if q.count() != 20 {
		t.Fatalf("want 20 messages in 24 h, got %d", q.count())
	}
	if !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("dropped alert must be logged: %s", buf.String())
	}
	// The cap counts every kind.
	for i := 0; i < 5; i++ {
		a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
	}
	if q.count() != 20 {
		t.Fatalf("cap must hold across kinds, got %d", q.count())
	}
	c.advance(24 * time.Hour)
	a.LoginSucceeded(ctx, "owner@kergui.sn", "10.2.0.1")
	if q.count() != 21 {
		t.Fatalf("after 24 h alerts go again, got %d", q.count())
	}
}

func TestDailyCapCountsAlertsNotAdmins(t *testing.T) {
	a, q, _, _ := newAlerts(t) // two admins
	for i := 0; i < 20; i++ {
		a.LoginSucceeded(ctx, "owner@kergui.sn", fmt.Sprintf("10.1.0.%d", i))
	}
	if q.count() != 40 {
		t.Fatalf("20 alerts to 2 admins = 40 messages, got %d", q.count())
	}
}

func TestDisabledSendsNothing(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	a.Cfg.Enabled = false
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	for i := 0; i < 200; i++ {
		a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
		a.Blocked(ctx, "1.1.1.1", "/api/v1/auth/")
		a.Denied(ctx, "1.1.1.1")
	}
	if q.count() != 0 || buf.Len() != 0 {
		t.Fatalf("disabled must do nothing: %d sent, log %q", q.count(), buf.String())
	}
}

func TestNoAdminNumbersLogsOnly(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	a.Admins = admins()
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	if q.count() != 0 {
		t.Fatalf("nothing must be queued, got %d", q.count())
	}
	if strings.Count(buf.String(), "level=WARN") != 1 {
		t.Fatalf("want one warning line, got %q", buf.String())
	}
	if strings.Contains(buf.String(), "owner@kergui.sn") {
		t.Fatalf("log must not carry the account: %q", buf.String())
	}
}

func TestAdminsErrorLogsOnly(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	a.Admins = func(context.Context) ([]string, error) { return nil, errors.New("db down") }
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	if q.count() != 0 || !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("admins error: %d sent, log %q", q.count(), buf.String())
	}
}

func TestNotLinkedLogsOnly(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	a.Linked = func(context.Context) bool { return false }
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	if q.count() != 0 {
		t.Fatalf("nothing must be queued, got %d", q.count())
	}
	if strings.Count(buf.String(), "level=WARN") != 1 {
		t.Fatalf("want one warning line, got %q", buf.String())
	}
}

func TestQueueErrorIsLogged(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	q.err = errors.New("queue full")
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	if !strings.Contains(buf.String(), "queue full") {
		t.Fatalf("queue error must be logged: %q", buf.String())
	}
	if strings.Contains(buf.String(), "+221771234567") {
		t.Fatalf("log must mask the phone: %q", buf.String())
	}
}

func TestBadAdminNumberSkipped(t *testing.T) {
	a, q, _, buf := newAlerts(t)
	a.Admins = admins("not a phone", "+221771234567")
	a.LoginSucceeded(ctx, "owner@kergui.sn", "1.1.1.1")
	if q.count() != 1 || !strings.Contains(buf.String(), "level=WARN") {
		t.Fatalf("bad number: %d sent, log %q", q.count(), buf.String())
	}
}

func TestCanceledContextStillQueues(t *testing.T) {
	a, q, _, _ := newAlerts(t)
	var seen []error
	a.Queue = queueFunc(func(c context.Context, d messages.Direct) error {
		seen = append(seen, c.Err())
		return q.EnqueueWhatsApp(c, d)
	})
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	a.LoginSucceeded(cctx, "owner@kergui.sn", "1.1.1.1")
	if q.count() != 2 || seen[0] != nil {
		t.Fatalf("canceled request must still queue: %d sent, ctx err %v", q.count(), seen)
	}
}

type queueFunc func(context.Context, messages.Direct) error

func (f queueFunc) EnqueueWhatsApp(c context.Context, d messages.Direct) error { return f(c, d) }

func TestFormatDuration(t *testing.T) {
	cases := map[time.Duration]string{
		0:                              "1 min",
		20 * time.Second:               "1 min",
		4 * time.Minute:                "4 min",
		59 * time.Minute:               "59 min",
		time.Hour:                      "1 h",
		time.Hour + 12*time.Minute:     "1 h 12 min",
		26*time.Hour + 3*time.Minute:   "26 h 3 min",
		4*time.Minute + 40*time.Second: "4 min",
	}
	for d, want := range cases {
		if got := formatDuration(d); got != want {
			t.Errorf("formatDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestZeroConfigFallsBackToDefaults(t *testing.T) {
	a, q, _, _ := newAlerts(t)
	a.Cfg = Config{Enabled: true}
	a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
	if q.count() != 0 {
		t.Fatalf("a zero threshold must mean the default, not 0: %d sent", q.count())
	}
}

func TestConcurrentUse(t *testing.T) {
	a, _, _, _ := newAlerts(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				a.LoginFailed(ctx, "a@b.c", "1.1.1.1")
				a.Blocked(ctx, "1.1.1.1", "/api/v1/auth/")
				a.Denied(ctx, "1.1.1.1")
				a.LoginSucceeded(ctx, "o@k.sn", fmt.Sprintf("1.1.%d.%d", i, j))
			}
		}(i)
	}
	wg.Wait()
}

var _ Observer = (*Alerts)(nil)
