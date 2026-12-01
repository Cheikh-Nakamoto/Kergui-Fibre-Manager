package complaints

// The WhatsApp messages that are not for Kergui (#166), on Postgres:
// `make hub-test` and CI set KERGUI_HUB_TEST_DATABASE_URL. The database is
// shared and never reset, so every test draws its own numbers.

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	kernelauth "github.com/agile-factory/kernel/kernel/auth"
	"github.com/agile-factory/kernel/kernel/events"
	"github.com/agile-factory/kernel/kernel/migrator"
	"github.com/agile-factory/kernel/platform/audit"
	"github.com/agile-factory/kernel/platform/auth"
	"github.com/agile-factory/kernel/platform/membership"
	"github.com/agile-factory/kernel/platform/notification"
	"github.com/agile-factory/kernel/platform/tenant"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/agents"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts"
	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/identity"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/inventory"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/messages"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/relay"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/replyblock"
)

const testDatabaseEnv = "KERGUI_HUB_TEST_DATABASE_URL"

// queue is the WhatsApp queue: what would have gone out.
type queue struct {
	mu   sync.Mutex
	sent []messages.Direct
}

func (q *queue) EnqueueWhatsApp(_ context.Context, d messages.Direct) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sent = append(q.sent, d)
	return nil
}

// to is what went to one number.
func (q *queue) to(p alertsdomain.Phone) []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []string
	for _, d := range q.sent {
		if d.Phone == p {
			out = append(out, d.Text)
		}
	}
	return out
}

// journal is the action log.
type journal struct {
	mu    sync.Mutex
	lines []audit.LogEventParams
}

func (j *journal) Execute(_ context.Context, p audit.LogEventParams) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.lines = append(j.lines, p)
}

// has reports whether the log holds a gesture of kind whose summary
// contains text.
func (j *journal) has(kind actionlogKind, text string) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, l := range j.lines {
		if l.Action == kind && strings.Contains(fmt.Sprint(l.Metadata[actionlog.MetaSummary]), text) {
			return true
		}
	}
	return false
}

type pgWorld struct {
	m     *Module
	pool  *pgxpool.Pool
	queue *queue
	log   *journal
	now   time.Time
	// admin is the back-office admin the gestures are made as.
	admin context.Context
}

func newPGWorld(t *testing.T) *pgWorld {
	t.Helper()
	dsn := os.Getenv(testDatabaseEnv)
	if dsn == "" {
		t.Skipf("%s not set: skipping the Postgres integration test", testDatabaseEnv)
	}
	// The hub's own order (internal/hub/app).
	if err := migrator.Run(dsn, []migrator.Source{
		{Name: "events", FS: events.Migrations, Path: "migrations"},
		{Name: "tenant", FS: tenant.Migrations, Path: "migrations"},
		{Name: "auth", FS: auth.Migrations, Path: "migrations"},
		{Name: "membership", FS: membership.Migrations, Path: "migrations"},
		{Name: "audit", FS: audit.Migrations, Path: "migrations"},
		{Name: "notification", FS: notification.Migrations, Path: "migrations"},
		{Name: "hub_agents", FS: agents.Migrations, Path: "migrations"},
		{Name: "hub_relay", FS: relay.Migrations, Path: "migrations"},
		{Name: "hub_inventory", FS: inventory.Migrations, Path: "migrations"},
		{Name: "hub_alerts", FS: alerts.Migrations, Path: "migrations"},
		{Name: "hub_replyblock", FS: replyblock.Migrations, Path: "migrations"},
		{Name: "hub_licensing", FS: licensing.Migrations, Path: "migrations"},
		{Name: "hub_identity", FS: identity.Migrations, Path: "migrations"},
		{Name: "hub_admin", FS: admin.Migrations, Path: "migrations"},
		{Name: "hub_messages", FS: messages.Migrations, Path: "migrations"},
		{Name: "hub_complaints", FS: Migrations, Path: "migrations"},
	}); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &pgWorld{pool: pool, queue: &queue{}, log: &journal{}, now: time.Now().UTC().Truncate(time.Second)}
	w.m = New(Config{Pool: pool, WhatsApp: w.queue, Audit: w.log, Now: func() time.Time { return w.now }})
	w.admin = kernelauth.WithUserID(context.Background(), uuid.NewString())
	return w
}

func newPhone() alertsdomain.Phone {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return alertsdomain.Phone(fmt.Sprintf("+22177%07d", binary.BigEndian.Uint32(b[:])%10_000_000))
}

func (w *pgWorld) write(from alertsdomain.Phone, text string) {
	w.m.Receive(context.Background(), alertsdomain.InboundMessage{From: from, Text: text})
}

func (w *pgWorld) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := w.pool.Exec(context.Background(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func (w *pgWorld) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// complaintsOf are a number's complaints, newest first.
func (w *pgWorld) complaintsOf(t *testing.T, p alertsdomain.Phone) []Complaint {
	t.Helper()
	list, err := w.m.List(context.Background(), Filter{Phone: string(p)})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

// offTopicOf are a number's messages in « Hors Kergui », newest first.
func (w *pgWorld) offTopicOf(t *testing.T, p alertsdomain.Phone) []OffTopic {
	t.Helper()
	list, err := w.m.OffTopic(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var out []OffTopic
	for _, o := range list {
		if o.phone == string(p) {
			out = append(out, o)
		}
	}
	return out
}

func TestPostgres_AKerguiAccountSaysHelloAndGetsAComplaint(t *testing.T) {
	w := newPGWorld(t)
	p := newPhone()
	w.exec(t, `INSERT INTO hub_licensing_accounts (id, phone) VALUES ($1, $2)`, uuid.NewString(), string(p))

	w.write(p, "bonjour")
	list := w.complaintsOf(t, p)
	if len(list) != 1 {
		t.Fatalf("%d complaints, want 1", len(list))
	}
	if list[0].UnknownNumber {
		t.Fatal("an account's complaint is marked « numéro inconnu »")
	}
	if sent := w.queue.to(p); len(sent) != 1 || sent[0] != AckNew(list[0].Number) {
		t.Fatalf("sent %q, want the acknowledgement", sent)
	}
	if n := len(w.offTopicOf(t, p)); n != 0 {
		t.Fatalf("%d messages in « Hors Kergui »", n)
	}
}

func TestPostgres_AnAlertsNumberIsKnown(t *testing.T) {
	w := newPGWorld(t)
	p := newPhone()
	w.exec(t, `INSERT INTO hub_whatsapp_optins (tenant_id, user_id, phone) VALUES ($1, $2, $3)`,
		uuid.NewString(), uuid.NewString(), string(p))
	w.write(p, "Tu peux m'appeler ?")
	if list := w.complaintsOf(t, p); len(list) != 1 || list[0].UnknownNumber {
		t.Fatalf("complaints = %+v, want one, not « numéro inconnu »", list)
	}
}

func TestPostgres_AnUnknownNumberChattingIsNotForKergui(t *testing.T) {
	w := newPGWorld(t)
	p := newPhone()
	before, err := w.m.Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	w.write(p, "Salut, on se voit ce soir ?")
	if n := len(w.complaintsOf(t, p)); n != 0 {
		t.Fatalf("%d complaints, want none", n)
	}
	if sent := w.queue.to(p); len(sent) != 0 {
		t.Fatalf("the sender received %q", sent)
	}
	off := w.offTopicOf(t, p)
	if len(off) != 1 || off[0].Body != "Salut, on se voit ce soir ?" || !off[0].At.Equal(w.now) {
		t.Fatalf("« Hors Kergui » = %+v", off)
	}
	if off[0].Phone != p.Masked() {
		t.Fatalf("the number shows as %q, want it masked (%q)", off[0].Phone, p.Masked())
	}
	after, err := w.m.Count(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if after.Open != before.Open {
		t.Fatalf("open complaints %d → %d", before.Open, after.Open)
	}
	// « Merci » from an unknown number is still nothing at all.
	w.write(p, "Merci 🙏")
	if n := len(w.offTopicOf(t, p)); n != 1 {
		t.Fatalf("« Merci » went to « Hors Kergui » (%d)", n)
	}
}

func TestPostgres_AnUnknownNumberTalkingAboutItsBoxIsAComplaint(t *testing.T) {
	w := newPGWorld(t)
	p := newPhone()
	w.write(p, "ma box ne marche plus")
	list := w.complaintsOf(t, p)
	if len(list) != 1 || !list[0].UnknownNumber || list[0].Category != CategoryBox {
		t.Fatalf("complaints = %+v, want one box complaint marked « numéro inconnu »", list)
	}
	if sent := w.queue.to(p); len(sent) != 1 || sent[0] != AckNew(list[0].Number) {
		t.Fatalf("sent %q, want the acknowledgement", sent)
	}
	c, err := w.m.Find(context.Background(), list[0].ID, false)
	if err != nil || !c.UnknownNumber {
		t.Fatalf("Find = %+v, %v", c, err)
	}
	// The next line joins it: the number now has an open complaint.
	w.write(p, "Salut ?")
	if n := w.count(t, `SELECT count(*) FROM hub_complaint_messages WHERE complaint_id = $1`, c.ID); n != 2 {
		t.Fatalf("%d messages on the complaint, want 2", n)
	}
}

func TestPostgres_IgnoreANumberThenItIsAComplaint(t *testing.T) {
	w := newPGWorld(t)
	ctx := w.admin

	// « Ignorer ce numéro »: the next message, about Kergui, is set aside.
	p := newPhone()
	w.write(p, "Joyeux anniversaire !")
	off := w.offTopicOf(t, p)
	if len(off) != 1 {
		t.Fatalf("« Hors Kergui » = %+v", off)
	}
	if _, err := w.m.IgnoreNumber(ctx, off[0].ID); err != nil {
		t.Fatal(err)
	}
	w.write(p, "ma box ne marche plus")
	if n := len(w.complaintsOf(t, p)); n != 0 {
		t.Fatalf("an ignored number made %d complaint(s)", n)
	}
	if sent := w.queue.to(p); len(sent) != 0 {
		t.Fatalf("an ignored number received %q", sent)
	}
	if n := len(w.offTopicOf(t, p)); n != 2 {
		t.Fatalf("%d messages in « Hors Kergui », want 2", n)
	}
	if !w.log.has(actionlog.KindWhatsAppNumberIgnored, p.Masked()) {
		t.Fatalf("« Ignorer ce numéro » is not in the log: %+v", w.log.lines)
	}

	// « C'est une plainte »: the complaint opens with the message, without
	// an acknowledgement, and the number is a customer's from then on.
	q := newPhone()
	w.write(q, "Tu peux m'appeler ?")
	off = w.offTopicOf(t, q)
	if len(off) != 1 {
		t.Fatalf("« Hors Kergui » = %+v", off)
	}
	c, err := w.m.OffTopicToComplaint(ctx, off[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if c.Source != SourceWhatsApp || c.UnknownNumber || len(c.Messages) != 1 || c.Messages[0].Body != "Tu peux m'appeler ?" {
		t.Fatalf("the complaint = %+v", c)
	}
	if sent := w.queue.to(q); len(sent) != 0 {
		t.Fatalf("« C'est une plainte » sent %q", sent)
	}
	if n := len(w.offTopicOf(t, q)); n != 0 {
		t.Fatalf("the message is still in « Hors Kergui »")
	}
	if !w.log.has(actionlog.KindOffTopicToComplaint, fmt.Sprintf("n° %d", c.Number)) {
		t.Fatalf("« C'est une plainte » is not in the log: %+v", w.log.lines)
	}
	if _, err := w.m.Close(ctx, c.ID, ""); err != nil {
		t.Fatal(err)
	}
	w.write(q, "On se voit ce soir ?")
	list := w.complaintsOf(t, q)
	if len(list) != 2 || list[0].UnknownNumber {
		t.Fatalf("a customer's number made %+v", list)
	}
	if sent := w.queue.to(q); len(sent) != 1 || sent[0] != AckNew(list[0].Number) {
		t.Fatalf("sent %q, want the acknowledgement", sent)
	}

	// « Supprimer ».
	r := newPhone()
	w.write(r, "Coucou")
	off = w.offTopicOf(t, r)
	if _, err := w.m.DeleteOffTopic(ctx, off[0].ID); err != nil {
		t.Fatal(err)
	}
	if n := len(w.offTopicOf(t, r)); n != 0 {
		t.Fatalf("a deleted message is still there")
	}
	if !w.log.has(actionlog.KindOffTopicDeleted, r.Masked()) {
		t.Fatalf("« Supprimer » is not in the log")
	}
	if _, err := w.m.DeleteOffTopic(ctx, off[0].ID); err != ErrNotFound {
		t.Fatalf("deleting twice: %v", err)
	}
}

func TestPostgres_NotForKergui(t *testing.T) {
	w := newPGWorld(t)
	ctx := w.admin
	bg := context.Background()

	// One admin number, the summary due, every other complaint told.
	var saved *string
	_ = w.pool.QueryRow(bg, `SELECT value::text FROM hub_settings WHERE key = $1`, SettingAdmins).Scan(&saved)
	t.Cleanup(func() {
		if saved == nil {
			w.exec(t, `DELETE FROM hub_settings WHERE key = $1`, SettingAdmins)
		} else {
			w.exec(t, `UPDATE hub_settings SET value = $2::jsonb WHERE key = $1`, SettingAdmins, *saved)
		}
	})
	adminPhone := newPhone()
	w.exec(t, `INSERT INTO hub_settings (key, value) VALUES ($1, jsonb_build_array($2::text))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, SettingAdmins, string(adminPhone))

	p := newPhone()
	w.write(p, "Wave m'a débité deux fois")
	list := w.complaintsOf(t, p)
	if len(list) != 1 || !list[0].UnknownNumber {
		t.Fatalf("complaints = %+v", list)
	}
	ackOnly := len(w.queue.to(p))
	w.exec(t, `UPDATE hub_complaints SET summarized_at = now() WHERE summarized_at IS NULL AND id <> $1`, list[0].ID)
	w.exec(t, `INSERT INTO hub_settings (key, value) VALUES ($1, jsonb_build_object('at', $2::timestamptz))
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, SettingSummary, w.now.Add(-time.Hour))
	// A known number's complaint keeps its place.
	k := newPhone()
	w.exec(t, `INSERT INTO hub_licensing_accounts (id, phone) VALUES ($1, $2)`, uuid.NewString(), string(k))
	w.write(k, "bonjour")
	kc := w.complaintsOf(t, k)
	if _, err := w.m.NotForKergui(ctx, fmt.Sprint(kc[0].Number)); err != ErrKnownNumber {
		t.Fatalf("« Pas pour Kergui » on a known number's complaint: %v", err)
	}
	w.exec(t, `UPDATE hub_complaints SET summarized_at = now() WHERE id = $1`, kc[0].ID)
	before, err := w.m.Count(bg)
	if err != nil {
		t.Fatal(err)
	}

	c, err := w.m.NotForKergui(ctx, fmt.Sprint(list[0].Number))
	if err != nil {
		t.Fatal(err)
	}
	if c.Number != list[0].Number {
		t.Fatalf("NotForKergui = %+v", c)
	}
	if n := len(w.complaintsOf(t, p)); n != 0 {
		t.Fatalf("the complaint is still a complaint")
	}
	after, err := w.m.Count(bg)
	if err != nil {
		t.Fatal(err)
	}
	if after.Open != before.Open-1 {
		t.Fatalf("open complaints %d → %d, want one less", before.Open, after.Open)
	}
	off := w.offTopicOf(t, p)
	if len(off) != 1 || off[0].Body != "Wave m'a débité deux fois" || off[0].FromComplaint != c.Number {
		t.Fatalf("« Hors Kergui » = %+v", off)
	}
	if sent := w.queue.to(p); len(sent) != ackOnly {
		t.Fatalf("the customer was told: %q", sent[ackOnly:])
	}
	if !w.log.has(actionlog.KindComplaintNotForKergui, fmt.Sprintf("n° %d", c.Number)) {
		t.Fatalf("« Pas pour Kergui » is not in the log")
	}
	s, err := w.m.Summarize(bg)
	if err != nil {
		t.Fatal(err)
	}
	if s.New != 0 || len(w.queue.to(adminPhone)) != 0 {
		t.Fatalf("the summary counted it: %+v", s)
	}
	if _, err := w.m.NotForKergui(ctx, fmt.Sprint(c.Number)); err != ErrNotFound {
		t.Fatalf("twice: %v", err)
	}
}

func TestPostgres_OffTopicIsErasedAfter30Days(t *testing.T) {
	w := newPGWorld(t)
	bg := context.Background()
	old, young := newPhone(), newPhone()
	w.write(old, "Salut, on se voit ce soir ?")
	w.now = w.now.Add(2 * 24 * time.Hour)
	w.write(young, "Salut, on se voit demain ?")

	w.now = w.now.Add(29*24*time.Hour + time.Minute) // old: 31 days, young: 29
	if _, err := w.m.PurgeOffTopic(bg); err != nil {
		t.Fatal(err)
	}
	if n := w.count(t, `SELECT count(*) FROM hub_complaint_offtopic WHERE phone = $1`, string(old)); n != 0 {
		t.Fatalf("a 31-day-old message is still stored")
	}
	if n := len(w.offTopicOf(t, young)); n != 1 {
		t.Fatalf("a 29-day-old message is gone")
	}
}

// The migration (#166): an open WhatsApp complaint from a number without a
// Kergui account stays a complaint, marked « numéro inconnu »; an
// account's, or one from the app, is not marked.
func TestPostgres_MigrationMarksTheUnknownNumbersOpenComplaint(t *testing.T) {
	w := newPGWorld(t)
	bg := context.Background()
	stranger, customer := newPhone(), newPhone()
	w.exec(t, `INSERT INTO hub_licensing_accounts (id, phone) VALUES ($1, $2)`, uuid.NewString(), string(customer))
	ids := map[string]string{}
	for name, row := range map[string][2]string{
		"stranger": {string(stranger), SourceWhatsApp},
		"customer": {string(customer), SourceWhatsApp},
		"app":      {string(stranger), SourceApp},
	} {
		id := uuid.NewString()
		ids[name] = id
		w.exec(t, `INSERT INTO hub_complaints (id, source, category, phone) VALUES ($1, $2, 'autre', $3)`, id, row[1], row[0])
	}
	up, err := Migrations.ReadFile("migrations/0003_offtopic.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(bg, string(up)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"stranger": true, "customer": false, "app": false} {
		c, err := w.m.Find(bg, ids[name], false)
		if err != nil {
			t.Fatal(err)
		}
		if c.UnknownNumber != want || c.Status != StatusOpen {
			t.Errorf("%s: unknownNumber = %v, status = %s; want %v, open", name, c.UnknownNumber, c.Status, want)
		}
	}
}
