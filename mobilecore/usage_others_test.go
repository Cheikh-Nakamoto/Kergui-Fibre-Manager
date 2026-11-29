package mobilecore

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// Issue #149: at home the Conso tab read the phone's base (counted since the
// start of the month), through the relay the relay's (counted since it
// started): the month « melted » when the owner left home. Now the phone
// merges what the other cores measured, day by day, by the hub's rule
// (#139): at home from the hub's backup, away from the relay's answer. The
// same month shows the same total either way, the hub's own.
func TestUsage_SameTotalAtHomeAndThroughTheRelay(t *testing.T) {
	nov := func(d, h int) time.Time { return time.Date(2026, 11, d, h, 0, 0, 0, time.UTC) }
	const tv, laptop = "02:00:00:00:00:aa", "02:00:00:00:00:bb"
	station := func(mac string, link int, rx, tx uint64) mockrouter.Station {
		return mockrouter.Station{MAC: mac, Hostname: "Appareil", IP: "192.168.1.50", LinkSecs: link, Rx: rx, Tx: tx}
	}
	// step joins the stations with their new counters at a moment, then
	// takes a sample: what moved since the previous one is that day's.
	step := func(c *Core, clk *fakeClock, box *mockrouter.F6600P, at time.Time, st ...mockrouter.Station) {
		t.Helper()
		clk.set(at)
		for _, s := range st {
			box.Join(s)
		}
		sample(t, c)
	}

	// The phone measured from the 27th to the morning of the 28th.
	phone, pclk, pbox := meteredCore(t, nov(27, 8))
	step(phone, pclk, pbox, nov(27, 8), station(tv, 60, 0, 0), station(laptop, 60, 0, 0)) // baseline
	step(phone, pclk, pbox, nov(27, 20), station(tv, 3_600, 30, 270), station(laptop, 3_600, 10, 90))
	step(phone, pclk, pbox, nov(28, 9), station(tv, 7_200, 50, 450), station(laptop, 7_200, 10, 90))
	// The relay started on the 28th and measured more of it, and the 29th.
	relay, rclk, rbox := meteredCore(t, nov(28, 7))
	step(relay, rclk, rbox, nov(28, 7), station(tv, 60, 0, 0)) // baseline
	step(relay, rclk, rbox, nov(28, 22), station(tv, 3_600, 70, 630))
	step(relay, rclk, rbox, nov(29, 9), station(tv, 7_200, 100, 900))
	// Per day for the TV: the 27th 300 (phone), the 28th max(200, 700) =
	// 700, the 29th 300 (relay); the laptop 100 on the 27th: 1 400.
	const want = 1_400

	// The hub merges the two cores' daily backups (#139).
	hubArchive := backup.Merge(readArchive(t, phone), readArchive(t, relay))
	var hubMonth int64
	for _, u := range hubArchive.Usage {
		if u.Month == "2026-11" {
			hubMonth += u.Bytes
		}
	}
	if hubMonth != want {
		t.Fatalf("the hub's month = %d, want %d", hubMonth, want)
	}

	// At home: the phone reads the hub's backup now and then.
	raw, err := hubArchive.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"archive": base64.StdEncoding.EncodeToString(raw)})
	if status, out := call(t, phone, "POST", "/api/usage/others", string(body)); status != http.StatusOK {
		t.Fatalf("POST /api/usage/others (archive) = %d %s", status, out)
	}
	home := monthTotal(usageOf(t, phone, ""))

	// Away: the relay's answer, as the hub carries it, handed to the phone,
	// on each refresh: twice counts once.
	status, relayAnswer := call(t, relay, "GET", "/api/usage", "")
	if status != http.StatusOK {
		t.Fatalf("relay GET /api/usage = %d %s", status, relayAnswer)
	}
	for range 2 {
		if status, out := call(t, phone, "POST", "/api/usage/others", `{"usage":`+relayAnswer+`}`); status != http.StatusOK {
			t.Fatalf("POST /api/usage/others (relay) = %d %s", status, out)
		}
	}
	away := monthTotal(usageOf(t, phone, ""))

	if home != want || away != want {
		t.Fatalf("the month at home = %d, through the relay = %d; want %d both", home, away, want)
	}
	// What the relay alone measured is less: that was the bug.
	if alone := monthTotal(usageOf(t, relay, "")); alone >= want {
		t.Errorf("the relay alone = %d, want less than %d", alone, want)
	}
	// The TV's figures say others counted; its split covers it all.
	if u := usageOf(t, phone, "")[tv]; u.Bytes != 1_300 || u.Sent+u.Received != 1_300 {
		t.Errorf("the TV = %+v, want 1300, split all of it", u)
	}
}

func readArchive(t *testing.T, c *Core) backup.Archive {
	t.Helper()
	status, body := call(t, c, "GET", "/api/export", "")
	if status != http.StatusOK {
		t.Fatalf("GET /api/export = %d %s", status, body)
	}
	var exp struct {
		Archive string `json:"archive"`
	}
	if err := json.Unmarshal([]byte(body), &exp); err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(exp.Archive)
	if err != nil {
		t.Fatal(err)
	}
	a, err := backup.Read(raw)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func monthTotal(rows map[string]usageRow) uint64 {
	var n uint64
	for _, r := range rows {
		n += r.Bytes
	}
	return n
}
