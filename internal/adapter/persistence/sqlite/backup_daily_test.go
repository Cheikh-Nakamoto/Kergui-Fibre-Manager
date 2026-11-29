package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// Issue #139: the backup carries each device's consumption day by day (the
// core's usage_daily), and an import counts a day the two sides measured
// once: the larger figure, as the hub merges.

// measure records what a core measured for a device at a moment, as a
// sampling round does (the month and the day together).
func measure(t *testing.T, db *sqlite.DB, router, mac string, at time.Time, sent, received uint64) {
	t.Helper()
	if err := sqlite.NewUsageRepo(db).RecordSamples(context.Background(), router, at, nil,
		map[domain.MAC]domain.UsageDelta{mustMAC(t, mac): {Sent: sent, Received: received}}); err != nil {
		t.Fatal(err)
	}
}

// dayOf is a device's day as the Conso tab merges it (#149).
func dayOf(t *testing.T, db *sqlite.DB, router, mac, day string) (bytes, sent, received int64) {
	t.Helper()
	u, err := sqlite.NewUsageRepo(db).UsageByPeriod(context.Background(), router, day[:7])
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range u {
		if r.MAC != mustMAC(t, mac) {
			continue
		}
		for _, d := range r.Days {
			if d.Day == day {
				return int64(d.Bytes), int64(d.Sent), int64(d.Received)
			}
		}
	}
	t.Fatalf("day %s %s: none", mac, day)
	return
}

func TestBackupCarriesTheDaysAndCountsADayOnce(t *testing.T) {
	ctx := context.Background()
	const box, tv = "192-168-1-1", "aa:bb:cc:00:00:01"
	nov27 := time.Date(2026, 11, 27, 20, 0, 0, 0, time.Local)
	nov28 := nov27.Add(24 * time.Hour)

	// The relay measured the 27th; the phone measured the 27th too (less of
	// it) and the 28th.
	relay := newDB(t)
	measure(t, relay, box, tv, nov27, 70, 630)
	a, err := sqlite.ExportArchive(ctx, relay)
	if err != nil {
		t.Fatal(err)
	}
	if !a.HasDaily || len(a.Daily) != 1 || a.Daily[0] != (backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630}) {
		t.Fatalf("the relay's export days = %+v", a.Daily)
	}
	archive, err := a.Bytes()
	if err != nil {
		t.Fatal(err)
	}

	phone := newDB(t)
	measure(t, phone, box, tv, nov27, 50, 450)
	measure(t, phone, box, tv, nov28, 20, 180)
	for range 2 { // a second import changes nothing more
		res, err := sqlite.ImportBackup(ctx, phone, box, archive)
		if err != nil {
			t.Fatal(err)
		}
		if res.Days != 1 {
			t.Fatalf("days imported = %d, want 1", res.Days)
		}
		if b, s, r := dayOf(t, phone, box, tv, "2026-11-27"); b != 700 || s != 70 || r != 630 {
			t.Errorf("the 27th = %d (%d / %d), want the relay's 700 (70 / 630), once", b, s, r)
		}
		if b, _, _ := dayOf(t, phone, box, tv, "2026-11-28"); b != 200 {
			t.Errorf("the 28th = %d, want the phone's own 200", b)
		}
		// The month is its days: 900, not the 700 either side had.
		if n := usageOf(t, phone, box, tv, "2026-11"); n != 900 {
			t.Errorf("November = %d, want 900", n)
		}
	}

	// A device's day seen under two boxes (the core changed box) leaves the
	// export once, its larger figure.
	measure(t, phone, "router", tv, nov28, 1, 1)
	a, err = sqlite.ExportArchive(ctx, phone)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.Daily) != 2 || a.Daily[0].Bytes+a.Daily[1].Bytes != 900 {
		t.Fatalf("the phone's export days = %+v", a.Daily)
	}
}

// An older backup (no conso_jour.csv) leaves the days alone.
func TestBackupWithoutDaysLeavesTheDays(t *testing.T) {
	ctx := context.Background()
	const box, tv = "192-168-1-1", "aa:bb:cc:00:00:01"
	phone := newDB(t)
	measure(t, phone, box, tv, time.Date(2026, 11, 27, 20, 0, 0, 0, time.Local), 10, 90)
	old, err := backup.Archive{Usage: []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 40}}}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	res, err := sqlite.ImportBackup(ctx, phone, box, old)
	if err != nil || res.Days != 0 {
		t.Fatalf("import = %+v, %v", res, err)
	}
	if b, _, _ := dayOf(t, phone, box, tv, "2026-11-27"); b != 100 {
		t.Errorf("the 27th = %d, want 100", b)
	}
	if n := usageOf(t, phone, box, tv, "2026-11"); n != 100 {
		t.Errorf("November = %d, want 100", n)
	}
}

// Issue #149: an import used to write the other side's day into this core's
// own figures, and this core's next samples added to it: the day the two had
// both measured counted the overlap twice (the relay's 700, then the phone's
// own 500 more of the same day). An import keeps the other side apart.
func TestImportThenSampling_CountsADayOnce(t *testing.T) {
	ctx := context.Background()
	const box, tv = "192-168-1-1", "aa:bb:cc:00:00:01"
	evening := time.Date(2026, 11, 28, 20, 0, 0, 0, time.Local)

	// The relay measured 700 on the 28th, all of it.
	relay := newDB(t)
	measure(t, relay, box, tv, evening, 70, 630)
	archive, err := sqlite.ExportBackup(ctx, relay)
	if err != nil {
		t.Fatal(err)
	}

	// The phone had seen 200 of that day when it imported the backup, then
	// saw the rest, 500 more: the same traffic the relay had counted.
	phone := newDB(t)
	measure(t, phone, box, tv, evening, 20, 180)
	if _, err := sqlite.ImportBackup(ctx, phone, box, archive); err != nil {
		t.Fatal(err)
	}
	measure(t, phone, box, tv, evening.Add(time.Hour), 50, 450)

	if b, s, r := dayOf(t, phone, box, tv, "2026-11-28"); b != 700 || s != 70 || r != 630 {
		t.Errorf("the 28th = %d (%d / %d), want 700 (70 / 630): both measured it, once", b, s, r)
	}
	if n := usageOf(t, phone, box, tv, "2026-11"); n != 700 {
		t.Errorf("November = %d, want 700, not 1200", n)
	}
}
