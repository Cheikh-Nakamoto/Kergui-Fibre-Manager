package mobilecore

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// The household's backup and the closed Wi-Fi (RFC-007 D10, #110): the
// backup keeps the reservation (reserved or not, the visitors' networks),
// the « déconnecté du Wi-Fi » flags and the approvals; restoring it on a new
// phone brings them back and never closes the box by itself — not at the
// import, not at the next device listing, not when a window the old phone
// had open would have ended.

// exportedArchive is GET /api/export's archive.
func exportedArchive(t *testing.T, c *Core) string {
	t.Helper()
	status, out := call(t, c, "GET", "/api/export", "")
	if status != http.StatusOK {
		t.Fatalf("export = %d %s", status, out)
	}
	var exp struct{ Archive string }
	if err := json.Unmarshal([]byte(out), &exp); err != nil || exp.Archive == "" {
		t.Fatalf("export body = %s (%v)", out, err)
	}
	return exp.Archive
}

type importAnswer struct {
	Devices      int  `json:"devices"`
	Approved     int  `json:"approved"`
	WiFiReserved bool `json:"wifi_reserved"`
}

func importArchive(t *testing.T, c *Core, archive string) importAnswer {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"archive": archive})
	status, out := call(t, c, "POST", "/api/import", string(body))
	if status != http.StatusOK {
		t.Fatalf("import = %d %s", status, out)
	}
	var res importAnswer
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("decode import: %v\n%s", err, out)
	}
	return res
}

func visitorAPs(t *testing.T, c *Core) []string {
	t.Helper()
	_, body := call(t, c, "GET", "/api/wifi/lock", "")
	var st struct {
		VisitorAPs []string `json:"visitor_aps"`
	}
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatalf("decode: %v\n%s", err, body)
	}
	return st.VisitorAPs
}

// reservedHousehold is the old phone: AP5 is the visitors', the laptop is
// blocked and « déconnecté du Wi-Fi », a tablet was authorised by hand, the
// Wi-Fi is reserved and an add window runs.
func reservedHousehold(t *testing.T) string {
	t.Helper()
	c, _, box := lockCore(t)
	if status, body := call(t, c, "POST", "/api/devices/"+lockLaptop+"/block", `{"cut_wifi":true}`); status != http.StatusOK {
		t.Fatalf("block and cut = %d %s", status, body)
	}
	box.Join(mockrouter.Station{MAC: lockStranger, Hostname: "Tablette", IP: "192.168.1.31", AP: lockAP1})
	devices(t, c)
	if status, body := call(t, c, "PUT", "/api/approvals/"+lockStranger, ""); status != http.StatusOK {
		t.Fatalf("authorise = %d %s", status, body)
	}
	if status, body := call(t, c, "POST", "/api/wifi/lock/close", `{"visitor_aps":["`+lockAP5+`"]}`); status != http.StatusOK {
		t.Fatalf("close = %d %s", status, body)
	}
	if status, body := call(t, c, "POST", "/api/wifi/lock/window", `{"action":"open"}`); status != http.StatusOK {
		t.Fatalf("window = %d %s", status, body)
	}
	noHazard(t, box)
	return exportedArchive(t, c)
}

func TestBackup_RestoresTheClosedWiFiWithoutClosingTheBox(t *testing.T) {
	archive := reservedHousehold(t)
	raw, _ := base64.StdEncoding.DecodeString(archive)
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if !slices.Contains(names, "wifi.csv") {
		t.Fatalf("archive files = %v, want wifi.csv too", names)
	}

	// The new phone, on a box whose Wi-Fi is open.
	c, clk, box := lockCore(t)
	writes := box.WiFiWrites()
	res := importArchive(t, c, archive)
	if !res.WiFiReserved || res.Approved < 2 {
		t.Fatalf("import = %+v, want the reservation said and the approvals counted", res)
	}
	if box.WiFiWrites() != writes || box.WiFiPolicy(lockAP1) != "Disabled" || box.WiFiPolicy(lockAP5) != "Disabled" {
		t.Fatalf("the import wrote to the box: %d writes, modes %s %s", box.WiFiWrites()-writes, box.WiFiPolicy(lockAP1), box.WiFiPolicy(lockAP5))
	}

	st := lockState(t, c)
	if !st.Intended || st.State != "open" || !st.FoundOpen || st.Window.Until != "" {
		t.Fatalf("status after the import = %+v, want reserved by the household, found open, no window", st)
	}
	if !slices.Equal(st.Cut, []string{lockLaptop}) {
		t.Fatalf("cut = %v, want the laptop", st.Cut)
	}
	if v := visitorAPs(t, c); !slices.Equal(v, []string{lockAP5}) {
		t.Fatalf("visitor networks = %v, want %s", v, lockAP5)
	}
	if !approvalsOf(t, c)[lockStranger] {
		t.Fatal("the tablet authorised on the old phone is not authorised")
	}

	// The old phone's window would be over by now: nothing closes the box.
	clk.set(gateT0.Add(30 * time.Minute))
	devices(t, c)
	lockState(t, c)
	if box.WiFiWrites() != writes || box.WiFiPolicy(lockAP1) != "Disabled" {
		t.Fatalf("a listing after the import closed the box: modes %s %s", box.WiFiPolicy(lockAP1), box.WiFiPolicy(lockAP5))
	}
	noHazard(t, box)
}

// A backup older than what this phone did since keeps this phone's
// reservation: an import never turns back a later « Rouvrir » or « Réserver ».
func TestBackup_AnOlderReservationLeavesTheLaterOne(t *testing.T) {
	archive := reservedHousehold(t) // reserved at gateT0

	c, clk, box := lockCore(t)
	clk.set(gateT0.Add(time.Hour))
	closeWiFi(t, c)
	if status, body := call(t, c, "POST", "/api/wifi/lock/open", ""); status != http.StatusOK {
		t.Fatalf("open = %d %s", status, body)
	}
	writes := box.WiFiWrites()
	if res := importArchive(t, c, archive); res.WiFiReserved {
		t.Fatalf("import = %+v, want this phone's later « Rouvrir » kept", res)
	}
	if st := lockState(t, c); st.Intended || st.State != "open" || st.FoundOpen {
		t.Fatalf("status = %+v, want open as this phone left it", st)
	}
	if box.WiFiWrites() != writes {
		t.Fatal("the import wrote to the box")
	}
	noHazard(t, box)
}

// « autorise » in the backup decides; a backup that does not say (older, or
// a PC's) keeps the old rule: a named device is authorised.
func TestBackup_TheApprovalColumnDecides(t *testing.T) {
	c := approvalDemo(t)
	approvedList(t, c)
	call(t, c, "DELETE", "/api/approvals/"+laptop, "")

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("appareils.csv")
	_, _ = w.Write([]byte("mac,nom,notes,premiere_vue,fabricant,hote,autorise,deconnecte_wifi\n" +
		"AC:BB:CC:00:00:22,PC du bureau,,,,,non,\n" +
		DemoVisitorMAC + ",,,,,,oui,\n"))
	w, _ = zw.Create("conso.csv")
	_, _ = w.Write([]byte("mac,mois,octets\n"))
	_ = zw.Close()

	res := importArchive(t, c, base64.StdEncoding.EncodeToString(buf.Bytes()))
	if res.Approved != 1 || res.WiFiReserved {
		t.Fatalf("import = %+v", res)
	}
	got := approvalsOf(t, c)
	if got[laptop] {
		t.Fatal("a device the backup says is not authorised was authorised by its name")
	}
	if !got[DemoVisitorMAC] {
		t.Fatal("a device the backup says is authorised was not")
	}
}
