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

func dayOf(t *testing.T, db *sqlite.DB, router, mac, day string) (bytes, sent, received int64) {
	t.Helper()
	if err := db.SQL().QueryRow(`SELECT bytes, sent, received FROM usage_daily WHERE router_id=? AND mac=? AND day=?`,
		router, mustMAC(t, mac).String(), day).Scan(&bytes, &sent, &received); err != nil {
		t.Fatalf("usage_daily %s %s: %v", mac, day, err)
	}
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
