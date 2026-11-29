package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// Issue #149: the relay's answer, handed over by the owner's phone, is kept
// apart; the phone's month merges it day by day, and handing it over again
// (each refresh through the relay) counts nothing more.
func TestUsageRepo_RecordOthersMergesDayByDay(t *testing.T) {
	ctx := context.Background()
	repo := sqlite.NewUsageRepo(newDB(t))
	tv := domain.MustMAC("aa:bb:cc:00:00:01")
	at := func(d int) time.Time { return time.Date(2026, 11, d, 20, 0, 0, 0, time.UTC) }
	add := func(d int, sent, received uint64) {
		t.Helper()
		if err := repo.RecordSamples(ctx, "r", at(d), nil, map[domain.MAC]domain.UsageDelta{tv: {Sent: sent, Received: received}}); err != nil {
			t.Fatal(err)
		}
	}
	// The phone measured the 27th and part of the 28th.
	add(27, 30, 270)
	add(28, 20, 180)
	relay := []domain.Usage{{MAC: tv, Period: "2026-11", Bytes: 1000, Sent: 100, Received: 900, Days: []domain.DayUsage{
		{Day: "2026-11-28", Bytes: 700, Sent: 70, Received: 630},
		{Day: "2026-11-29", Bytes: 300, Sent: 30, Received: 270},
	}}}
	for range 2 {
		if err := repo.RecordOthers(ctx, "r", at(29), relay); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.UsageByPeriod(ctx, "r", "2026-11")
	if err != nil || len(got) != 1 {
		t.Fatalf("UsageByPeriod = %+v, %v", got, err)
	}
	if u := got[0]; u.Bytes != 1300 || u.Sent != 130 || u.Received != 1170 || !u.Others || len(u.Days) != 3 {
		t.Fatalf("November = %+v, want 300 + 700 + 300 = 1300, others", u)
	}

	// The phone then sees the rest of the 28th: the relay had it already.
	add(28, 50, 450)
	if got, _ := repo.UsageByPeriod(ctx, "r", "2026-11"); got[0].Bytes != 1300 {
		t.Errorf("November after the phone's own 28th = %d, want 1300", got[0].Bytes)
	}
	// The device's curve agrees with the tab.
	months, err := repo.DeviceMonths(ctx, "r", tv, "2026-11", "2026-11")
	if err != nil || len(months) != 1 || months[0].Bytes != 1300 {
		t.Errorf("DeviceMonths = %+v, %v; want 1300", months, err)
	}
	// Another router knows nothing of it.
	if u, _ := repo.UsageByPeriod(ctx, "other", "2026-11"); len(u) != 0 {
		t.Errorf("another router = %+v", u)
	}
}
