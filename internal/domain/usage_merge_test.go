package domain

import (
	"reflect"
	"testing"
)

// Issue #149: the Conso tab merges what this core measured with what the
// other cores measured (the relay, the hub's backup) by the hub's own rule
// (#139): a day both saw keeps the larger figure, never the sum, and the
// month is at least each side's month and the sum of the merged days.

func TestMergeUsage_ADayBothSawCountsOnce(t *testing.T) {
	own := Usage{Bytes: 500, Sent: 50, Received: 450, Days: []DayUsage{
		{Day: "2026-11-27", Bytes: 300, Sent: 30, Received: 270},
		{Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
	}}
	other := Usage{Bytes: 1000, Sent: 100, Received: 900, Days: []DayUsage{
		{Day: "2026-11-28", Bytes: 700, Sent: 70, Received: 630},
		{Day: "2026-11-29", Bytes: 300, Sent: 30, Received: 270},
	}}
	got := MergeUsage(own, other)
	// 27th: only here (300); 28th: the larger, the other's 700; 29th: only
	// there (300). Never 200 + 700 for the 28th.
	if got.Bytes != 1300 || got.Sent != 130 || got.Received != 1170 {
		t.Fatalf("merged = %d (%d / %d), want 1300 (130 / 1170)", got.Bytes, got.Sent, got.Received)
	}
	want := []DayUsage{
		{Day: "2026-11-27", Bytes: 300, Sent: 30, Received: 270},
		{Day: "2026-11-28", Bytes: 700, Sent: 70, Received: 630},
		{Day: "2026-11-29", Bytes: 300, Sent: 30, Received: 270},
	}
	if !reflect.DeepEqual(got.Days, want) {
		t.Errorf("days = %+v, want %+v", got.Days, want)
	}
	if !got.Others || got.SplitSince != "" {
		t.Errorf("others = %v, split since %q; want true, \"\" (the split covers it all)", got.Others, got.SplitSince)
	}
	// The order of the two sides does not matter.
	if back := MergeUsage(other, own); back.Bytes != got.Bytes || !reflect.DeepEqual(back.Days, got.Days) {
		t.Errorf("merged the other way = %+v", back)
	}
}

func TestMergeUsage_OnlyHereSaysNoOthers(t *testing.T) {
	own := Usage{Bytes: 500, Sent: 50, Received: 450, Days: []DayUsage{{Day: "2026-11-27", Bytes: 500, Sent: 50, Received: 450}}}
	// The hub's backup holds what this core sent it, smaller since.
	other := Usage{Bytes: 400, Days: []DayUsage{{Day: "2026-11-27", Bytes: 400, Sent: 40, Received: 360}}}
	got := MergeUsage(own, other)
	if got.Bytes != 500 || got.Others {
		t.Errorf("merged = %d, others %v; want 500, false", got.Bytes, got.Others)
	}
}

// A month measured before the days were kept, or brought by an older
// backup, has no days: it is a floor, never added to the days.
func TestMergeUsage_AMonthWithoutDaysIsAFloor(t *testing.T) {
	own := Usage{Bytes: 1_100, Days: []DayUsage{{Day: "2026-11-22", Bytes: 100, Sent: 20, Received: 80}}}
	other := Usage{Bytes: 30, Days: []DayUsage{{Day: "2026-11-28", Bytes: 30, Sent: 3, Received: 27}}}
	got := MergeUsage(own, other)
	if got.Bytes != 1_100 {
		t.Fatalf("merged = %d, want the month's 1100 (not 1130: its undated part may hold the 28th)", got.Bytes)
	}
	if got.Sent != 23 || got.Received != 107 || got.SplitSince != "2026-11-22" {
		t.Errorf("split = %d / %d since %q, want 23 / 107 since 2026-11-22", got.Sent, got.Received, got.SplitSince)
	}
	if got.Others {
		t.Error("others = true, but the other side added nothing to the month")
	}
}

func TestMergeUsage_SplitSinceSkipsTheDaysWithoutDirection(t *testing.T) {
	// The 1st holds what was counted before the direction was kept.
	own := Usage{Bytes: 1_000, Days: []DayUsage{
		{Day: "2026-11-01", Bytes: 900},
		{Day: "2026-11-21", Bytes: 0},
		{Day: "2026-11-22", Bytes: 60, Sent: 10, Received: 50},
		{Day: "2026-11-23", Bytes: 40, Sent: 5, Received: 35},
	}}
	got := MergeUsage(own, Usage{})
	if got.Bytes != 1_000 || got.Sent != 15 || got.Received != 85 || got.SplitSince != "2026-11-22" {
		t.Errorf("merged = %d (%d / %d since %q), want 1000 (15 / 85 since 2026-11-22)", got.Bytes, got.Sent, got.Received, got.SplitSince)
	}
}

func TestMergeUsage_NothingSplitSaysNoDate(t *testing.T) {
	got := MergeUsage(Usage{Bytes: 87}, Usage{})
	if got.Bytes != 87 || got.Sent != 0 || got.Received != 0 || got.SplitSince != "" {
		t.Errorf("merged = %+v", got)
	}
}
