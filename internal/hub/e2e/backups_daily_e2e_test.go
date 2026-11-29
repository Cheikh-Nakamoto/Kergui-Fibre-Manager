package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
)

// TestE2E_DailyConsumptionBackupCountsADayOnce is issue #139 end to end on
// the real hub and Postgres: the PC relay (the lease holder) sends its daily
// backup with each device's days, the owner's phone then sends its own with
// a day the relay measured too: the hub keeps each day once (the larger
// figure), the month is the sum of the days, and the list and the box's
// backup say when the last daily backup came and from whom. A backup
// without days (an older relay) changes neither.
func TestE2E_DailyConsumptionBackupCountsADayOnce(t *testing.T) {
	ownerNumber := "+22176" + randomDigits(t, 7)
	const box, tv = "192-168-1-1", "aa:bb:cc:00:00:01"
	clk := &fakeClock{now: time.Now().UTC().Truncate(time.Second)}
	w := newWorldWith(t, fastTimings, withPhoneOwner(ownerNumber), withClock(clk))
	owner := w.owner
	owner.registerNetwork(w.boxPin)
	owner.publishBundle(w.boxPin)
	path := owner.tenantPath("router/backups/" + box)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state, _, err := agent.Enroll(ctx, w.hub.URL, owner.invite("pc"), "PC du salon", "pc", http.DefaultClient)
	if err != nil {
		t.Fatalf("Enroll: %v", err)
	}
	withDays := func(month int64, days ...backup.Day) []byte {
		b, err := backup.Archive{
			Devices: []backup.Device{{MAC: tv, Name: "Télé"}},
			Usage:   []backup.Usage{{MAC: tv, Month: "2026-11", Bytes: month}},
			Daily:   days, HasDaily: true,
		}.Bytes()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// 1. The relay's daily backup.
	relayAt := clk.Now().UTC()
	st, body := relayPut(t, w.hub.URL, state.Token, box, withDays(700, backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630}))
	if st != http.StatusOK || str(body, "dailyBy") != "relay" || str(body, "dailyAt") == "" {
		t.Fatalf("relay PUT = %d %v", st, body)
	}

	// 2. The owner's phone: the 27th seen less, and the 28th.
	clk.advance(time.Hour)
	phoneAt := clk.Now().UTC()
	st, body = owner.call(http.MethodPut, path, map[string]any{"archive": base64.StdEncoding.EncodeToString(withDays(700,
		backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 500, Sent: 50, Received: 450},
		backup.Day{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
	))})
	if st != http.StatusOK || body["merged"] != true || str(body, "dailyBy") != "phone" {
		t.Fatalf("owner PUT = %d %v", st, body)
	}

	// 3. An older relay's backup, without days.
	clk.advance(time.Hour)
	old, err := backup.Archive{Devices: []backup.Device{{MAC: tv, Name: "Télé"}}}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if st, body := relayPut(t, w.hub.URL, state.Token, box, old); st != http.StatusOK || str(body, "dailyBy") != "phone" {
		t.Fatalf("older relay PUT = %d %v", st, body)
	}

	got := downloaded(t, owner.call, path)
	want := withDays(900,
		backup.Day{MAC: tv, Day: "2026-11-27", Bytes: 700, Sent: 70, Received: 630},
		backup.Day{MAC: tv, Day: "2026-11-28", Bytes: 200, Sent: 20, Received: 180},
	)
	if !bytes.Equal(got, want) {
		t.Fatalf("the hub's backup:\n%v\nwant\n%v", unzipped(t, got), unzipped(t, want))
	}
	st, body = owner.call(http.MethodGet, owner.tenantPath("router/backups"), nil)
	list, _ := body["backups"].([]any)
	if st != http.StatusOK || len(list) != 1 {
		t.Fatalf("list = %d %v", st, body)
	}
	item := list[0].(map[string]any)
	at, err := time.Parse(time.RFC3339Nano, str(item, "dailyAt"))
	if err != nil || !at.Equal(phoneAt) || str(item, "dailyBy") != "phone" {
		t.Fatalf("list item = %v, want the phone's daily backup at %v (the relay's was %v)", item, phoneAt, relayAt)
	}
}
