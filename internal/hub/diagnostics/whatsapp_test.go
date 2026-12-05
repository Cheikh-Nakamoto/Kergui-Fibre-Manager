package diagnostics

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/messages"
)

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

func (q *queue) take() []messages.Direct {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.sent
	q.sent = nil
	return out
}

const backOffice = "https://kergui.click/admin"

var admins = []string{"+221770000001", "+221780000002"}

func newAlerts(q *queue, now *time.Time) *WhatsAppAlerts {
	return &WhatsAppAlerts{
		Admins:     func(context.Context) ([]string, error) { return admins, nil },
		Queue:      q,
		BackOffice: backOffice,
		Now:        func() time.Time { return *now },
	}
}

func signalOf(kind SignalKind) Signal {
	return Signal{
		Kind: kind,
		Group: Group{ID: "5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00", Platform: "android", Stage: "reach",
			Code: "LOCAL_NETWORK_DENIED", Title: "reach · LOCAL_NETWORK_DENIED", Status: StatusNew, FixedInBuild: 0},
		Report: Report{ID: "8d1e2f3a-4b5c-4d6e-8f70-81a2b3c4d5e6", App: App{Version: "0.3.7", Build: 38, Channel: "play"},
			Device: Device{Platform: "android", Manufacturer: "OPPO", Model: "CPH2307"}},
	}
}

func TestAlertText_SaysANewGroupWithItsBuildPhoneAndLink(t *testing.T) {
	got := AlertText(signalOf(SignalNewGroup), backOffice)
	want := "Nouvelle erreur Kergui : reach · LOCAL_NETWORK_DENIED · build 38 · OPPO CPH2307. " +
		"https://kergui.click/admin/erreurs/5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00"
	if got != want {
		t.Fatalf("text =\n%q\nwant\n%q", got, want)
	}
}

func TestAlertText_SaysARegressionWithTheBuildItCameBackIn(t *testing.T) {
	s := signalOf(SignalRegression)
	s.Group.Title, s.Group.FixedInBuild, s.Report.App.Build = "Le réseau local est refusé", 40, 41
	got := AlertText(s, backOffice+"/")
	want := "Erreur revenue après correction (build 41) : Le réseau local est refusé. " +
		"https://kergui.click/admin/erreurs/5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00"
	if got != want {
		t.Fatalf("text =\n%q\nwant\n%q", got, want)
	}
}

func TestPhoneModel_NamesTheMakerOnce(t *testing.T) {
	for _, c := range []struct{ maker, model, want string }{
		{"OPPO", "CPH2307", "OPPO CPH2307"},
		{"samsung", "SM-A125F", "samsung SM-A125F"},
		{"OnePlus", "OnePlus 8", "OnePlus 8"},
		{"Google", "google Pixel 7", "google Pixel 7"},
		{"", "CPH2307", "CPH2307"},
		{"OPPO", "", "OPPO"},
		{"", "", ""},
	} {
		if got := phoneModel(Device{Manufacturer: c.maker, Model: c.model}); got != c.want {
			t.Errorf("phoneModel(%q, %q) = %q, want %q", c.maker, c.model, got, c.want)
		}
	}
	s := signalOf(SignalNewGroup)
	s.Report.Device.Manufacturer, s.Report.Device.Model = "", ""
	if got := AlertText(s, backOffice); got != "Nouvelle erreur Kergui : reach · LOCAL_NETWORK_DENIED · build 38. "+
		"https://kergui.click/admin/erreurs/5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00" {
		t.Fatalf("without a model: %q", got)
	}
}

func TestWhatsAppAlerts_OneTextPerAdminWithTheSignalsRef(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	q := &queue{}
	s := signalOf(SignalNewGroup)
	if err := newAlerts(q, &now).Notify(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	sent := q.take()
	if len(sent) != len(admins) {
		t.Fatalf("queued %d texts, want one per admin: %+v", len(sent), sent)
	}
	for i, d := range sent {
		if d.Phone != alertsdomain.Phone(admins[i]) || d.Text != AlertText(s, backOffice) || d.OptInRequired ||
			d.Ref != "error-group:5f0c7c1e-3b9a-4d1e-9b7a-2f6c8d4e1a00:new_group:8d1e2f3a-4b5c-4d6e-8f70-81a2b3c4d5e6" {
			t.Fatalf("text %d = %+v", i, d)
		}
	}
}

func TestWhatsAppAlerts_AnIgnoredGroupTellsNobody(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	q := &queue{}
	s := signalOf(SignalRegression)
	s.Group.Status = StatusIgnored
	if err := newAlerts(q, &now).Notify(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if sent := q.take(); len(sent) != 0 {
		t.Fatalf("an ignored group: %+v", sent)
	}
}

func TestWhatsAppAlerts_NoAdminNoText(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	q := &queue{}
	a := newAlerts(q, &now)
	a.Admins = func(context.Context) ([]string, error) { return nil, nil }
	if err := a.Notify(context.Background(), signalOf(SignalNewGroup)); err != nil {
		t.Fatal(err)
	}
	if sent := q.take(); len(sent) != 0 {
		t.Fatalf("no admin: %+v", sent)
	}
	a.Admins = func(context.Context) ([]string, error) { return nil, errors.New("db down") }
	if err := a.Notify(context.Background(), signalOf(SignalNewGroup)); err == nil {
		t.Fatal("the admins' numbers unreadable: no error")
	}
}

func TestWhatsAppAlerts_AFloodOfGroupsStopsAtTheDaysBudget(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	q := &queue{}
	a := newAlerts(q, &now)
	for i := range MaxAlertsPerDay {
		if err := a.Notify(context.Background(), signalOf(SignalNewGroup)); err != nil {
			t.Fatalf("alert %d: %v", i+1, err)
		}
		now = now.Add(time.Minute)
	}
	if n := len(q.take()); n != MaxAlertsPerDay*len(admins) {
		t.Fatalf("queued %d texts", n)
	}
	if err := a.Notify(context.Background(), signalOf(SignalNewGroup)); !errors.Is(err, ErrTooManyAlerts) {
		t.Fatalf("past the budget: %v", err)
	}
	if sent := q.take(); len(sent) != 0 {
		t.Fatalf("past the budget: %+v", sent)
	}
	// A day after the first, its room is back.
	now = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	if err := a.Notify(context.Background(), signalOf(SignalNewGroup)); err != nil {
		t.Fatal(err)
	}
	if n := len(q.take()); n != len(admins) {
		t.Fatalf("a day later: %d texts", n)
	}
}
