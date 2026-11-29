package agent

import (
	"context"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
)

// Issue #139: the relay that holds the box (the lease holder) sends its
// daily backup with each device's consumption day by day, once every 24 h
// by the relay's clock; a standby relay sends nothing, so two relays do not
// both send it.
func TestBackup_TheLeaseHolderSendsTheDaysEvery24Hours(t *testing.T) {
	w := newBackupWorld(t, false)
	day := backup.Day{MAC: houseKid, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630}
	w.agent.cfg.Backup = func(context.Context) ([]byte, error) {
		return backup.Archive{Usage: []backup.Usage{{MAC: houseKid, Month: "2026-11", Bytes: 700}}, Daily: []backup.Day{day}, HasDaily: true}.Bytes()
	}
	w.agent.cfg.BoxID = bkBoxID

	w.at(0)
	puts := w.hub.sent()
	if len(puts) != 1 {
		t.Fatalf("backups sent = %d, want 1", len(puts))
	}
	got, err := backup.Read(puts[0].archive)
	if err != nil {
		t.Fatal(err)
	}
	if !got.HasDaily || len(got.Daily) != 1 || got.Daily[0] != day {
		t.Fatalf("days that reached the hub = %+v, want %+v", got.Daily, day)
	}
	for _, d := range []time.Duration{time.Hour, 12 * time.Hour, 24*time.Hour - time.Second} {
		w.at(d)
	}
	if n := len(w.hub.sent()); n != 1 {
		t.Fatalf("backups within 24 h = %d, want 1", n)
	}
	for i, d := range []time.Duration{24 * time.Hour, 48 * time.Hour, 72 * time.Hour} {
		w.at(d)
		if n := len(w.hub.sent()); n != i+2 {
			t.Fatalf("backups after %s = %d, want %d", d, n, i+2)
		}
	}
}

func TestBackup_AStandbyRelaySendsNothing(t *testing.T) {
	w := newBackupWorld(t, true)
	w.hub.inner.standby = true
	w.at(0)
	w.at(25 * time.Hour)
	if n := len(w.hub.sent()); n != 0 {
		t.Fatalf("backups sent by a standby relay = %d, want 0 (only the lease holder sends)", n)
	}
}
