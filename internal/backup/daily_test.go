package backup_test

import (
	"bytes"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
)

// Issue #139: the consumption of each device, day by day (the core's
// usage_daily), travels in the backup as conso_jour.csv, so the hub keeps
// what each measurer (the owner's phone, the PC relay, a phone relay) saw,
// and a day two of them measured is counted once.

const (
	tv  = "aa:bb:cc:00:00:01"
	tab = "aa:bb:cc:00:00:02"
)

func TestDailyUsageRoundTrip(t *testing.T) {
	in := backup.Archive{
		Devices: []backup.Device{{MAC: tv, Name: "Télé"}},
		Usage:   []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 300}},
		Daily: []backup.Day{
			{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
			{MAC: tv, Day: "2026-11-27", Bytes: 100, Sent: 10, Received: 90},
		},
		HasDaily: true,
	}
	raw, err := in.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	files := entries(t, raw)
	want := "mac,jour,octets,envoyes,recus\n" +
		tv + ",2026-11-27,100,10,90\n" +
		tv + ",2026-11-28,200,20,180\n"
	if files[backup.DailyFile] != want {
		t.Fatalf("%s =\n%s\nwant\n%s", backup.DailyFile, files[backup.DailyFile], want)
	}
	got := mustRead(t, raw)
	if !got.HasDaily || len(got.Daily) != 2 || got.Daily[0] != in.Daily[1] || got.Daily[1] != in.Daily[0] {
		t.Fatalf("read back = %+v", got.Daily)
	}
	again, err := got.Bytes()
	if err != nil || !bytes.Equal(again, raw) {
		t.Error("a canonical archive with days does not read and write back to itself")
	}
}

// A backup without days (an older relay or app, a hand-made one) keeps the
// two files it always had, byte for byte: an older hub or app reads it as
// before, and the hub stores no empty file.
func TestNoDaysNoDailyFile(t *testing.T) {
	raw, err := backup.Archive{Usage: []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 1}}}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if got := entries(t, raw); len(got) != 2 {
		t.Fatalf("entries = %v, want appareils.csv and conso.csv only", got)
	}
	if a := mustRead(t, raw); a.HasDaily || len(a.Daily) != 0 {
		t.Fatalf("an archive without conso_jour.csv reads days: %+v", a)
	}
	// A measurer that knows days but has none yet still says so.
	raw, err = backup.Archive{HasDaily: true}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if a := mustRead(t, raw); !a.HasDaily {
		t.Fatal("an empty conso_jour.csv is not read as a daily backup")
	}
}

func TestReadSkipsBadDays(t *testing.T) {
	a := mustRead(t, zipOf(t, map[string]string{
		"appareils.csv": "mac,nom,notes,premiere_vue,fabricant,hote\n",
		"conso.csv":     "mac,mois,octets\n",
		"conso_jour.csv": "mac,jour,octets,envoyes,recus\n" +
			"AA-BB-CC-00-00-01,2026-11-28,5,1,4\n" + // canonicalised
			"not-a-mac,2026-11-28,5,1,4\n" +
			tv + ",2026-11,5,1,4\n" + // a month, not a day
			tv + ",2026-11-29,-3,0,0\n" +
			tv + ",2026-11-30,7\n", // an older or hand-made row: sent / received unknown
	}))
	want := []backup.Day{{MAC: tv, Day: "2026-11-28", Bytes: 5, Sent: 1, Received: 4}, {MAC: tv, Day: "2026-11-30", Bytes: 7}}
	if len(a.Daily) != len(want) || a.Daily[0] != want[0] || a.Daily[1] != want[1] {
		t.Fatalf("days = %+v, want %+v", a.Daily, want)
	}
}

// The merge rule (issue #139): a day keeps the larger figure of the two
// sides, never their sum. Every measurer reads the same counters of the same
// box and adds what they moved since its own previous reading: two phones,
// or a phone and a relay, that both measured a day each saw that day's
// traffic, not two halves of it. The larger one is the one that missed the
// least. A month is then at least the sum of its days, so a day only one side
// measured is never lost from the month.
func TestMergeCountsADayMeasuredTwiceOnce(t *testing.T) {
	relay := backup.Archive{
		Usage:    []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 700}},
		Daily:    []backup.Day{{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630}},
		HasDaily: true,
	}
	phone := backup.Archive{
		Usage: []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 700}, {MAC: tab, Month: "2026-11", Bytes: 9}},
		Daily: []backup.Day{
			{MAC: tv, Day: "2026-11-27", Bytes: 500, Sent: 50, Received: 450}, // the relay's day, seen less
			{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180}, // a day the relay did not send
		},
		HasDaily: true,
	}
	for name, got := range map[string]backup.Archive{
		"relay then phone": backup.Merge(backup.Merge(backup.Archive{}, relay), phone),
		"phone then relay": backup.Merge(backup.Merge(backup.Archive{}, phone), relay),
		"the same twice":   backup.Merge(backup.Merge(relay, phone), phone),
	} {
		wantDays := []backup.Day{
			{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630},
			{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
		}
		if !got.HasDaily || len(got.Daily) != len(wantDays) {
			t.Fatalf("%s: days = %+v, want %+v", name, got.Daily, wantDays)
		}
		for i := range wantDays {
			if got.Daily[i] != wantDays[i] {
				t.Errorf("%s: day %d = %+v, want %+v", name, i, got.Daily[i], wantDays[i])
			}
		}
		wantMonths := []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 900}, {MAC: tab, Month: "2026-11", Bytes: 9}}
		if len(got.Usage) != 2 || got.Usage[0] != wantMonths[0] || got.Usage[1] != wantMonths[1] {
			t.Errorf("%s: months = %+v, want %+v", name, got.Usage, wantMonths)
		}
	}
}

// A backup without days (an older relay) leaves the days the hub has, and
// does not make it a daily backup.
func TestMergeWithoutDaysKeepsTheStoredDays(t *testing.T) {
	stored := backup.Archive{Daily: []backup.Day{{MAC: tv, Day: "2026-11-27", Bytes: 7}}, HasDaily: true}
	got := backup.Merge(stored, backup.Archive{Usage: []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: 3}}})
	if !got.HasDaily || len(got.Daily) != 1 || got.Daily[0].Bytes != 7 {
		t.Fatalf("days = %+v", got.Daily)
	}
	if len(got.Usage) != 1 || got.Usage[0].Bytes != 7 {
		t.Fatalf("months = %+v, want the day's 7", got.Usage)
	}
	if got := backup.Merge(backup.Archive{}, backup.Archive{}); got.HasDaily {
		t.Fatal("two archives without days merged into one with days")
	}
}

// The hub keeps the days the cores keep (13 months, domain.UsageRetention…),
// counted back from the latest day it holds: the archive stays small.
func TestMergeDropsDaysPastTheRetention(t *testing.T) {
	got := backup.Merge(backup.Archive{}, backup.Archive{
		Daily: []backup.Day{
			{MAC: tv, Day: "2025-10-31", Bytes: 1},
			{MAC: tv, Day: "2025-11-01", Bytes: 2},
			{MAC: tv, Day: "2026-11-28", Bytes: 3},
		},
		HasDaily: true,
	})
	if len(got.Daily) != 2 || got.Daily[0].Day != "2025-11-01" {
		t.Fatalf("days = %+v, want from 2025-11-01", got.Daily)
	}
}
