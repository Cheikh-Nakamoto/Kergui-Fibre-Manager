package backup_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
)

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func entries(t *testing.T, archive []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(b)
	}
	return out
}

func mustRead(t *testing.T, archive []byte) backup.Archive {
	t.Helper()
	a, err := backup.Read(archive)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestReadSkipsBadRowsAndCanonicalisesMACs(t *testing.T) {
	a := mustRead(t, zipOf(t, map[string]string{
		"appareils.csv": "mac,nom,notes,premiere_vue,fabricant,hote\n" +
			"AA-BB-CC-00-00-01, Salon ,note,2026-01-02T03:04:05Z,Samsung,tv\n" +
			"not-a-mac,x,,,,\n" +
			"aa:bb:cc:00:00:02\n",
		"conso.csv": "mac,mois,octets\n" +
			"aa:bb:cc:00:00:01,2026-10,100\n" +
			"aa:bb:cc:00:00:01,octobre,5\n" +
			"aa:bb:cc:00:00:01,2026-11,-1\n" +
			"zz,2026-11,1\n",
	}))
	if len(a.Devices) != 2 {
		t.Fatalf("devices = %+v", a.Devices)
	}
	d := a.Devices[0]
	if d.MAC != "aa:bb:cc:00:00:01" || d.Name != "Salon" || d.Notes != "note" || d.Vendor != "Samsung" || d.Hostname != "tv" {
		t.Errorf("device = %+v", d)
	}
	if d.FirstSeen != time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
		t.Errorf("first seen = %d", d.FirstSeen)
	}
	if a.Devices[1].MAC != "aa:bb:cc:00:00:02" || a.Devices[1].Name != "" {
		t.Errorf("short row = %+v", a.Devices[1])
	}
	if len(a.Usage) != 1 || a.Usage[0] != (backup.Usage{MAC: "aa:bb:cc:00:00:01", Month: "2026-10", Bytes: 100}) {
		t.Errorf("usage = %+v", a.Usage)
	}
}

func TestReadRefusesWhatIsNotABackup(t *testing.T) {
	for name, archive := range map[string][]byte{
		"not a zip":     []byte("hello"),
		"no conso":      zipOf(t, map[string]string{"appareils.csv": "mac,nom\n"}),
		"wrong header":  zipOf(t, map[string]string{"appareils.csv": "foo\n", "conso.csv": "mac,mois,octets\n"}),
		"empty devices": zipOf(t, map[string]string{"appareils.csv": "", "conso.csv": "mac,mois,octets\n"}),
	} {
		if _, err := backup.Read(archive); !errors.Is(err, backup.ErrBadBackup) {
			t.Errorf("%s: err = %v, want ErrBadBackup", name, err)
		}
	}
}

func TestReadAcceptsASpreadsheetsSave(t *testing.T) {
	a := mustRead(t, zipOf(t, map[string]string{
		"sauvegarde/appareils.csv": "\xef\xbb\xbfmac;nom;notes;premiere_vue;fabricant;hote\naa:bb:cc:00:00:01;Télé;;;;\n",
		"sauvegarde/conso.csv":     "mac;mois;octets\naa:bb:cc:00:00:01;2026-10;7\n",
	}))
	if len(a.Devices) != 1 || a.Devices[0].Name != "Télé" || len(a.Usage) != 1 || a.Usage[0].Bytes != 7 {
		t.Fatalf("archive = %+v", a)
	}
}

// The written archive is the canonical one: only the two files and their
// columns, sorted, so nothing else a sender put in it (a password, another
// file, another column) survives a round trip.
func TestWriteKeepsOnlyTheBackupsColumns(t *testing.T) {
	in := zipOf(t, map[string]string{
		"appareils.csv": "mac,nom,notes,premiere_vue,fabricant,hote,mot_de_passe\n" +
			"aa:bb:cc:00:00:02,B,,,,,s3cret\n" +
			"aa:bb:cc:00:00:01,A,n,2026-01-02T03:04:05Z,V,h,s3cret\n",
		"conso.csv":  "mac,mois,octets\naa:bb:cc:00:00:01,2026-11,2\naa:bb:cc:00:00:01,2026-10,1\n",
		"vault.json": `{"password":"s3cret"}`,
	})
	out, err := mustRead(t, in).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got := entries(t, out)
	if len(got) != 2 {
		t.Fatalf("entries = %v", got)
	}
	wantDevices := "mac,nom,notes,premiere_vue,fabricant,hote\n" +
		"aa:bb:cc:00:00:01,A,n,2026-01-02T03:04:05Z,V,h\n" +
		"aa:bb:cc:00:00:02,B,,,,\n"
	if got[backup.DevicesFile] != wantDevices {
		t.Errorf("appareils.csv =\n%s\nwant\n%s", got[backup.DevicesFile], wantDevices)
	}
	wantUsage := "mac,mois,octets\naa:bb:cc:00:00:01,2026-10,1\naa:bb:cc:00:00:01,2026-11,2\n"
	if got[backup.UsageFile] != wantUsage {
		t.Errorf("conso.csv =\n%s\nwant\n%s", got[backup.UsageFile], wantUsage)
	}
	if strings.Contains(string(out), "s3cret") {
		t.Error("the password survived the round trip")
	}
	again, err := mustRead(t, out).Bytes()
	if err != nil || !bytes.Equal(again, out) {
		t.Error("a canonical archive does not read and write back to itself")
	}
}

// Merge applies the import's rules (owner decision, 2026-11-23): the
// incoming backup's names and notes win, an empty one leaves them; a device
// only one side knows is kept; the earliest first sighting; the larger month.
func TestMergeFollowsTheImportRules(t *testing.T) {
	jan, mar := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix(), time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC).Unix()
	stored := backup.Archive{
		Devices: []backup.Device{
			{MAC: "aa:bb:cc:00:00:01", Name: "Télé", Notes: "salon", FirstSeen: mar, Vendor: "LG", Hostname: "tv"},
			{MAC: "aa:bb:cc:00:00:02", Name: "Tablette", FirstSeen: jan},
			{MAC: "aa:bb:cc:00:00:03", Name: "Console"},
		},
		Usage: []backup.Usage{
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-10", Bytes: 500},
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-11", Bytes: 10},
		},
	}
	incoming := backup.Archive{
		Devices: []backup.Device{
			{MAC: "aa:bb:cc:00:00:01", Name: "Télé du salon", FirstSeen: jan, Vendor: "Other", Hostname: "other"},
			{MAC: "aa:bb:cc:00:00:02", Name: "", Notes: "à Awa", FirstSeen: mar, Hostname: "tab"},
			{MAC: "aa:bb:cc:00:00:04", Name: "PC", FirstSeen: mar},
		},
		Usage: []backup.Usage{
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-10", Bytes: 300},
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-11", Bytes: 40},
			{MAC: "aa:bb:cc:00:00:04", Month: "2026-11", Bytes: 9},
		},
	}
	got := backup.Merge(stored, incoming)
	want := backup.Archive{
		Devices: []backup.Device{
			// The incoming name wins, the stored notes stay (none came);
			// the earliest first sighting; vendor and host keep the first known.
			{MAC: "aa:bb:cc:00:00:01", Name: "Télé du salon", Notes: "salon", FirstSeen: jan, Vendor: "LG", Hostname: "tv"},
			// An empty name leaves the stored one; the notes come in.
			{MAC: "aa:bb:cc:00:00:02", Name: "Tablette", Notes: "à Awa", FirstSeen: jan, Hostname: "tab"},
			// Only the stored side knew it: kept.
			{MAC: "aa:bb:cc:00:00:03", Name: "Console"},
			// Only the incoming side knew it: added.
			{MAC: "aa:bb:cc:00:00:04", Name: "PC", FirstSeen: mar},
		},
		Usage: []backup.Usage{
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-10", Bytes: 500},
			{MAC: "aa:bb:cc:00:00:01", Month: "2026-11", Bytes: 40},
			{MAC: "aa:bb:cc:00:00:04", Month: "2026-11", Bytes: 9},
		},
	}
	if len(got.Devices) != len(want.Devices) || len(got.Usage) != len(want.Usage) {
		t.Fatalf("merge =\n%+v\nwant\n%+v", got, want)
	}
	for i := range want.Devices {
		if got.Devices[i] != want.Devices[i] {
			t.Errorf("device %d = %+v, want %+v", i, got.Devices[i], want.Devices[i])
		}
	}
	for i := range want.Usage {
		if got.Usage[i] != want.Usage[i] {
			t.Errorf("usage %d = %+v, want %+v", i, got.Usage[i], want.Usage[i])
		}
	}
}

// A device listed twice in one archive folds the way a sequential import
// does: a later non-empty name wins.
func TestMergeFoldsDuplicatesInOrder(t *testing.T) {
	got := backup.Merge(backup.Archive{}, backup.Archive{Devices: []backup.Device{
		{MAC: "aa:bb:cc:00:00:01", Name: "A"},
		{MAC: "aa:bb:cc:00:00:01", Name: "B"},
		{MAC: "aa:bb:cc:00:00:01", Name: ""},
	}})
	if len(got.Devices) != 1 || got.Devices[0].Name != "B" {
		t.Fatalf("devices = %+v", got.Devices)
	}
}

// The closed Wi-Fi in the backup (RFC-007 D10): the phone that runs it says
// for each device whether it is authorised and « déconnecté du Wi-Fi », and
// adds wifi.csv (reserved or not, the networks, since when). They read back
// as written.
func TestClosedWiFiRoundTrip(t *testing.T) {
	since := time.Date(2026, 11, 27, 9, 30, 0, 0, time.UTC).Unix()
	in := backup.Archive{
		Devices: []backup.Device{
			{MAC: "aa:bb:cc:00:00:01", Name: "Télé", Approved: backup.Yes, WiFiCut: backup.No},
			{MAC: "aa:bb:cc:00:00:02", Approved: backup.No, WiFiCut: backup.Yes},
		},
		WiFi: &backup.WiFi{
			Closed: true, HouseholdAPs: []string{"DEV.WIFI.AP1", "DEV.WIFI.AP5"}, VisitorAPs: []string{"DEV.WIFI.AP2"},
			VisitorsClosed: false, Since: since,
		},
	}
	raw, err := in.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got := entries(t, raw)
	wantDevices := "mac,nom,notes,premiere_vue,fabricant,hote,autorise,deconnecte_wifi\n" +
		"aa:bb:cc:00:00:01,Télé,,,,,oui,non\n" +
		"aa:bb:cc:00:00:02,,,,,,non,oui\n"
	if got[backup.DevicesFile] != wantDevices {
		t.Errorf("appareils.csv =\n%s\nwant\n%s", got[backup.DevicesFile], wantDevices)
	}
	wantWiFi := "reserve,reseaux_maison,reseaux_visiteurs,visiteurs_reserves,depuis\n" +
		"oui,DEV.WIFI.AP1 DEV.WIFI.AP5,DEV.WIFI.AP2,non,2026-11-27T09:30:00Z\n"
	if got[backup.WiFiFile] != wantWiFi {
		t.Errorf("wifi.csv =\n%s\nwant\n%s", got[backup.WiFiFile], wantWiFi)
	}
	back := mustRead(t, raw)
	if len(back.Devices) != 2 || back.Devices[0].Approved != backup.Yes || back.Devices[0].WiFiCut != backup.No ||
		back.Devices[1].Approved != backup.No || back.Devices[1].WiFiCut != backup.Yes {
		t.Fatalf("devices read back = %+v", back.Devices)
	}
	if w := back.WiFi; w == nil || !w.Closed || w.VisitorsClosed || w.Since != since ||
		strings.Join(w.HouseholdAPs, " ") != "DEV.WIFI.AP1 DEV.WIFI.AP5" || strings.Join(w.VisitorAPs, " ") != "DEV.WIFI.AP2" {
		t.Fatalf("wifi read back = %+v", back.WiFi)
	}
	again, err := back.Bytes()
	if err != nil || !bytes.Equal(again, raw) {
		t.Error("an archive with the closed Wi-Fi does not read and write back to itself")
	}
}

// A backup made before the closed Wi-Fi (or by a PC, which does not run it)
// knows nothing of it: the flags are unknown and there is no wifi.csv, and
// it writes back as it was. A spreadsheet's « ; » save of the new columns
// reads too.
func TestOlderBackupKnowsNothingOfTheWiFi(t *testing.T) {
	old := mustRead(t, zipOf(t, map[string]string{
		"appareils.csv": "mac,nom,notes,premiere_vue,fabricant,hote\naa:bb:cc:00:00:01,Télé,,,,\n",
		"conso.csv":     "mac,mois,octets\n",
	}))
	if d := old.Devices[0]; d.Approved != backup.Unknown || d.WiFiCut != backup.Unknown || old.WiFi != nil {
		t.Fatalf("an older backup = %+v %+v", d, old.WiFi)
	}
	raw, err := old.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	got := entries(t, raw)
	if _, ok := got[backup.WiFiFile]; ok || len(got) != 2 {
		t.Fatalf("entries = %v, want the two files only", got)
	}
	if !strings.HasPrefix(got[backup.DevicesFile], "mac,nom,notes,premiere_vue,fabricant,hote\n") {
		t.Fatalf("appareils.csv = %s", got[backup.DevicesFile])
	}

	saved := mustRead(t, zipOf(t, map[string]string{
		"appareils.csv": "mac;nom;notes;premiere_vue;fabricant;hote;autorise;deconnecte_wifi\naa:bb:cc:00:00:01;Télé;;;;;OUI;\n",
		"conso.csv":     "mac;mois;octets\n",
		"wifi.csv":      "reserve;reseaux_maison;reseaux_visiteurs;visiteurs_reserves;depuis\nnon;;;;\n",
	}))
	if d := saved.Devices[0]; d.Approved != backup.Yes || d.WiFiCut != backup.Unknown {
		t.Fatalf("a spreadsheet's save = %+v", d)
	}
	if saved.WiFi == nil || saved.WiFi.Closed || saved.WiFi.Since != 0 {
		t.Fatalf("its wifi.csv = %+v", saved.WiFi)
	}
	if _, err := backup.Read(zipOf(t, map[string]string{
		"appareils.csv": "mac,nom\n", "conso.csv": "mac,mois,octets\n", "wifi.csv": "nimporte,quoi\n",
	})); !errors.Is(err, backup.ErrBadBackup) {
		t.Fatalf("a wifi.csv that is not one: err = %v, want ErrBadBackup", err)
	}
}

// On the hub (#88), the PC's backup comes in beside the phone's: it says
// nothing of the closed Wi-Fi, which keeps what the phone sent. A flag the
// incoming side knows wins; of two wifi.csv, the later change (depuis) wins.
func TestMergeKeepsTheClosedWiFi(t *testing.T) {
	early := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).Unix()
	late := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).Unix()
	phone := backup.Archive{
		Devices: []backup.Device{
			{MAC: "aa:bb:cc:00:00:01", Name: "Télé", Approved: backup.Yes, WiFiCut: backup.No},
			{MAC: "aa:bb:cc:00:00:02", Approved: backup.No, WiFiCut: backup.Yes},
		},
		WiFi: &backup.WiFi{Closed: true, VisitorAPs: []string{"DEV.WIFI.AP2"}, Since: late},
	}
	pc := backup.Archive{Devices: []backup.Device{{MAC: "aa:bb:cc:00:00:01", Name: "Télé du salon"}, {MAC: "aa:bb:cc:00:00:02"}}}

	got := backup.Merge(phone, pc)
	if d := got.Devices[0]; d.Name != "Télé du salon" || d.Approved != backup.Yes || d.WiFiCut != backup.No {
		t.Fatalf("device 1 after the PC's backup = %+v", d)
	}
	if d := got.Devices[1]; d.Approved != backup.No || d.WiFiCut != backup.Yes {
		t.Fatalf("device 2 after the PC's backup = %+v", d)
	}
	if got.WiFi == nil || !got.WiFi.Closed || got.WiFi.Since != late {
		t.Fatalf("wifi after the PC's backup = %+v", got.WiFi)
	}
	if got := backup.Merge(pc, phone); got.WiFi == nil || !got.WiFi.Closed || got.Devices[1].WiFiCut != backup.Yes {
		t.Fatalf("the phone's backup on top of the PC's = %+v %+v", got.Devices, got.WiFi)
	}

	older := backup.Archive{
		Devices: []backup.Device{{MAC: "aa:bb:cc:00:00:02", Approved: backup.Yes, WiFiCut: backup.No}},
		WiFi:    &backup.WiFi{Closed: false, Since: early},
	}
	got = backup.Merge(phone, older)
	if got.WiFi == nil || !got.WiFi.Closed || got.WiFi.Since != late {
		t.Fatalf("an older wifi.csv replaced a later one: %+v", got.WiFi)
	}
	if d := got.Devices[1]; d.Approved != backup.Yes || d.WiFiCut != backup.No {
		t.Fatalf("the incoming flags did not win: %+v", d)
	}
	newer := backup.Archive{WiFi: &backup.WiFi{Closed: false, Since: late + 60}}
	if got := backup.Merge(phone, newer); got.WiFi == nil || got.WiFi.Closed {
		t.Fatalf("a later wifi.csv did not win: %+v", got.WiFi)
	}
}
