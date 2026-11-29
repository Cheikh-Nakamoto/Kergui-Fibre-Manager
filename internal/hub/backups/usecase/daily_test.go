package usecase_test

import (
	"context"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/backups/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/backups/usecase"
)

// Issue #139: the daily backup of each device's consumption. The lease
// holder (the relay that holds the box, else the owner's phone) sends its
// days once a day; the hub merges them by box, device and day, so a day the
// relay and then the phone measured is counted once, and it says when the
// last daily backup came and from whom.

func days(t *testing.T, month int64, ds ...backup.Day) []byte {
	t.Helper()
	b, err := backup.Archive{
		Usage: []backup.Usage{{MAC: "aa:bb:cc:00:00:01", Month: "2026-11", Bytes: month}},
		Daily: ds, HasDaily: true,
	}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSaveCountsADayTheRelayThenThePhoneMeasuredOnce(t *testing.T) {
	store, clk := newMem(), &clock{time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)}
	svc := &usecase.Service{Store: store, Now: clk.Now}
	ctx := context.Background()
	relay := domain.Source{Kind: domain.SourceRelay, ID: "agent-1"}
	phone := domain.Source{Kind: domain.SourcePhone, ID: "user-1"}
	const tv = "aa:bb:cc:00:00:01"

	// An older relay or phone (no days): not a daily backup.
	saved, err := svc.Save(ctx, tenant, box, phone, archive(t, nil, []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 1}}))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.DailyAt.IsZero() || saved.DailyBy != "" {
		t.Fatalf("a backup without days is a daily one: %+v", saved)
	}

	clk.t = clk.t.Add(time.Hour)
	relayAt := clk.t
	saved, err = svc.Save(ctx, tenant, box, relay, days(t, 700, backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630}))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.DailyAt.Equal(relayAt) || saved.DailyBy != domain.SourceRelay {
		t.Fatalf("daily backup = %v by %q, want %v by the relay", saved.DailyAt, saved.DailyBy, relayAt)
	}

	// The owner's phone measured the 27th too, and the 28th.
	clk.t = clk.t.Add(time.Hour)
	if _, err := svc.Save(ctx, tenant, box, phone, days(t, 700,
		backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 500, Sent: 50, Received: 450},
		backup.Day{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
	)); err != nil {
		t.Fatal(err)
	}
	// And the relay sends the same day again the next day.
	clk.t = clk.t.Add(24 * time.Hour)
	if _, err := svc.Save(ctx, tenant, box, relay, days(t, 700, backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630})); err != nil {
		t.Fatal(err)
	}

	got, err := svc.Get(ctx, tenant, box)
	if err != nil {
		t.Fatal(err)
	}
	if !got.DailyAt.Equal(clk.t) || got.DailyBy != domain.SourceRelay {
		t.Fatalf("last daily backup = %v by %q, want %v by the relay", got.DailyAt, got.DailyBy, clk.t)
	}
	a, err := backup.Read(got.Archive)
	if err != nil {
		t.Fatal(err)
	}
	want := []backup.Day{
		{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630},
		{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
	}
	if len(a.Daily) != len(want) || a.Daily[0] != want[0] || a.Daily[1] != want[1] {
		t.Fatalf("days = %+v, want each day once %+v", a.Daily, want)
	}
	if len(a.Usage) != 1 || a.Usage[0].Bytes != 900 {
		t.Fatalf("November = %+v, want 900 (700 + 200, never 1 400)", a.Usage)
	}

	// An older relay's backup afterwards keeps the days and the daily time.
	clk.t = clk.t.Add(time.Hour)
	saved, err = svc.Save(ctx, tenant, box, relay, archive(t, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !saved.DailyAt.Equal(clk.t.Add(-time.Hour)) || saved.DailyBy != domain.SourceRelay {
		t.Fatalf("a backup without days moved the daily time: %+v", saved)
	}
	if a := mustArchive(t, saved.Archive); len(a.Daily) != 2 {
		t.Fatalf("a backup without days lost the days: %+v", a.Daily)
	}
	list, err := svc.List(ctx, tenant)
	if err != nil || len(list) != 1 || list[0].DailyAt.IsZero() {
		t.Fatalf("list = %+v, %v", list, err)
	}
}

func mustArchive(t *testing.T, raw []byte) backup.Archive {
	t.Helper()
	a, err := backup.Read(raw)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
