package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// A Kergui backup (owner request, 2026-11-23): what a household told Kergui
// about its devices — names, notes, when each was first seen — and the
// monthly consumption, as a zip of two CSV files that open in a spreadsheet:
//
//	appareils.csv  mac, nom, notes, premiere_vue (RFC 3339), fabricant, hote
//	conso.csv      mac, mois (YYYY-MM), octets
//	conso_jour.csv mac, jour (YYYY-MM-DD), octets, envoyes, recus (#139)
//
// The box's password and the vault never go in it. The format, its reading
// and the import's merge rules live in internal/backup, shared with the hub
// (issue #88). The closed Wi-Fi's part of it (approvals, « déconnecté du
// Wi-Fi », wifi.csv) is added by the phone's core, which runs it (RFC-007
// D10): a PC's export has none. The export reads only the columns every schema version has,
// so a database from an older kergui works.

// BackupFile names the two entries of the archive.
const (
	BackupDevicesFile = backup.DevicesFile
	BackupUsageFile   = backup.UsageFile
)

// ErrBadBackup is an archive that is not a Kergui backup.
var ErrBadBackup = backup.ErrBadBackup

// ImportResult says what an import changed.
type ImportResult struct {
	Devices int `json:"devices"` // devices created or updated
	Named   int `json:"named"`   // devices given a name from the backup
	Usage   int `json:"usage"`   // monthly figures written
	Days    int `json:"days"`    // daily figures written (#139)
	// NamedMACs are the devices the backup gave a name, canonical lower-case.
	NamedMACs []string `json:"-"`
	// ApprovedMACs are the devices the backup says are authorised
	// (« autorise »: oui), or, in a backup that does not say (older, or a
	// PC's), the named ones, as a name given in the app authorises
	// (RFC-007 D10). Canonical lower-case. The host records them.
	ApprovedMACs []string `json:"-"`
	// CutMACs are the devices the backup says are « déconnectés du Wi-Fi »;
	// the import sets their flag (RFC-007 D5), never writes the box.
	CutMACs []string `json:"-"`
	// WiFi is the backup's closed Wi-Fi (wifi.csv), nil when it has none:
	// the host decides whether it replaces its own (mobilecore).
	WiFi *backup.WiFi `json:"-"`
}

type backupDevice struct {
	mac       string
	name      string
	notes     string
	firstSeen int64
	vendor    string
	hostname  string
	lastSeen  int64
}

// ExportBackup writes every router's devices and monthly consumption as a
// backup archive. A device known under several routers appears once: the
// most recently seen record, with its earliest first sighting.
func ExportBackup(ctx context.Context, db *DB) ([]byte, error) {
	a, err := ExportArchive(ctx, db)
	if err != nil {
		return nil, err
	}
	return a.Bytes()
}

// ExportArchive is ExportBackup before it is written, so a host that runs
// the closed Wi-Fi (the phone's core) adds what only it knows: the approvals
// and the household's reservation (RFC-007 D10). Its devices' closed-Wi-Fi
// flags are Unknown.
func ExportArchive(ctx context.Context, db *DB) (backup.Archive, error) {
	rows, err := db.sql.QueryContext(ctx,
		`SELECT mac, custom_name, notes, first_seen, vendor, hostname, last_seen FROM devices`)
	if err != nil {
		return backup.Archive{}, fmt.Errorf("export devices: %w", err)
	}
	byMAC := map[string]backupDevice{}
	for rows.Next() {
		var d backupDevice
		if err := rows.Scan(&d.mac, &d.name, &d.notes, &d.firstSeen, &d.vendor, &d.hostname, &d.lastSeen); err != nil {
			rows.Close()
			return backup.Archive{}, err
		}
		m, err := domain.ParseMAC(d.mac)
		if err != nil {
			continue
		}
		d.mac = strings.ToLower(m.String())
		if prev, ok := byMAC[d.mac]; ok {
			if prev.lastSeen > d.lastSeen {
				prev, d = d, prev
			}
			if prev.firstSeen > 0 && (d.firstSeen == 0 || prev.firstSeen < d.firstSeen) {
				d.firstSeen = prev.firstSeen
			}
			if d.name == "" {
				d.name = prev.name
			}
			if d.notes == "" {
				d.notes = prev.notes
			}
		}
		byMAC[d.mac] = d
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return backup.Archive{}, err
	}

	// The consumption: what this core measured and what it holds of the
	// other cores' (#149), each month and day its larger figure — a device
	// seen under several routers too —, the month at least the sum of its
	// days, as the hub merges (backup.Merge).
	usage := map[[2]string]int64{}
	for _, table := range []string{"usage", "usage_others"} {
		urows, err := db.sql.QueryContext(ctx, `SELECT mac, period, bytes FROM `+table)
		if err != nil {
			return backup.Archive{}, fmt.Errorf("export usage: %w", err)
		}
		for urows.Next() {
			var mac, period string
			var n int64
			if err := urows.Scan(&mac, &period, &n); err != nil {
				urows.Close()
				return backup.Archive{}, err
			}
			m, err := domain.ParseMAC(mac)
			if err != nil {
				continue
			}
			k := [2]string{strings.ToLower(m.String()), period}
			if n > usage[k] {
				usage[k] = n
			}
		}
		urows.Close()
		if err := urows.Err(); err != nil {
			return backup.Archive{}, err
		}
	}

	days := map[[2]string]backup.Day{}
	for _, table := range []string{"usage_daily", "usage_daily_others"} {
		drows, err := db.sql.QueryContext(ctx, `SELECT mac, day, bytes, sent, received FROM `+table)
		if err != nil {
			return backup.Archive{}, fmt.Errorf("export daily usage: %w", err)
		}
		for drows.Next() {
			var d backup.Day
			if err := drows.Scan(&d.MAC, &d.Day, &d.Bytes, &d.Sent, &d.Received); err != nil {
				drows.Close()
				return backup.Archive{}, err
			}
			m, err := domain.ParseMAC(d.MAC)
			if err != nil {
				continue
			}
			d.MAC = strings.ToLower(m.String())
			k := [2]string{d.MAC, d.Day}
			if cur, ok := days[k]; !ok || d.Bytes > cur.Bytes {
				days[k] = d
			}
		}
		drows.Close()
		if err := drows.Err(); err != nil {
			return backup.Archive{}, err
		}
	}
	sums := map[[2]string]int64{}
	for _, d := range days {
		if len(d.Day) >= 7 {
			sums[[2]string{d.MAC, d.Day[:7]}] += d.Bytes
		}
	}
	for k, n := range sums {
		if n > usage[k] {
			usage[k] = n
		}
	}

	out := backup.Archive{HasDaily: true}
	for _, d := range days {
		out.Daily = append(out.Daily, d)
	}
	for _, d := range byMAC {
		out.Devices = append(out.Devices, backup.Device{
			MAC: d.mac, Name: d.name, Notes: d.notes, FirstSeen: d.firstSeen, Vendor: d.vendor, Hostname: d.hostname,
		})
	}
	for k, n := range usage {
		out.Usage = append(out.Usage, backup.Usage{MAC: k[0], Month: k[1], Bytes: n})
	}
	return out, nil
}

// ImportBackup applies a backup archive to one router (the box the app is
// on), in one transaction. The backup wins (owner decision, 2026-11-23): a
// name or notes it carries replace the ones here; an empty one leaves them.
// A device not known here is added, offline. First sightings keep the
// earliest. The backup's consumption is kept as another core's (#149): the
// Conso tab shows, per month and day, the larger of the two, since both
// sides measured the same box.
func ImportBackup(ctx context.Context, db *DB, routerID string, archive []byte) (ImportResult, error) {
	in, err := backup.Read(archive)
	if err != nil {
		return ImportResult{}, err
	}
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return ImportResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var res ImportResult
	stamp := time.Now().UnixMilli()
	for _, d := range in.Devices {
		m, err := domain.ParseMAC(d.MAC)
		if err != nil {
			continue
		}
		mac := m.String()
		// A name or notes the backup changes count as an edit made now
		// (#95): the import is the household's, and the labels travel to the
		// relay with this stamp.
		if _, err := tx.ExecContext(ctx, `
INSERT INTO devices (id, router_id, mac, ip, hostname, custom_name, vendor, ssid, first_seen, last_seen, connected, blocked, notes, label_at)
VALUES (?1, ?2, ?3, '', ?4, ?5, ?6, '', ?7, 0, 0, 0, ?8, CASE WHEN ?5 <> '' OR ?8 <> '' THEN ?9 ELSE 0 END)
ON CONFLICT(router_id, mac) DO UPDATE SET
  label_at    = CASE WHEN (excluded.custom_name <> '' AND excluded.custom_name <> devices.custom_name)
                       OR (excluded.notes <> '' AND excluded.notes <> devices.notes)
                     THEN MAX(devices.label_at + 1, ?9) ELSE devices.label_at END,
  custom_name = CASE WHEN excluded.custom_name <> '' THEN excluded.custom_name ELSE devices.custom_name END,
  notes       = CASE WHEN excluded.notes <> '' THEN excluded.notes ELSE devices.notes END,
  hostname    = CASE WHEN devices.hostname = '' THEN excluded.hostname ELSE devices.hostname END,
  vendor      = CASE WHEN devices.vendor = '' THEN excluded.vendor ELSE devices.vendor END,
  first_seen  = CASE WHEN excluded.first_seen > 0 AND (devices.first_seen = 0 OR excluded.first_seen < devices.first_seen)
                     THEN excluded.first_seen ELSE devices.first_seen END`,
			routerID+"|"+mac, routerID, mac, d.Hostname, d.Name, d.Vendor, d.FirstSeen, d.Notes, stamp); err != nil {
			return ImportResult{}, fmt.Errorf("import %s: %w", mac, err)
		}
		res.Devices++
		lower := strings.ToLower(mac)
		if d.Name != "" {
			res.Named++
			res.NamedMACs = append(res.NamedMACs, lower)
		}
		if d.Approved == backup.Yes || d.Approved == backup.Unknown && d.Name != "" {
			res.ApprovedMACs = append(res.ApprovedMACs, lower)
		}
		if d.WiFiCut == backup.Yes {
			res.CutMACs = append(res.CutMACs, lower)
		}
	}
	res.WiFi = in.WiFi
	if res.Usage, res.Days, err = importOthersUsage(ctx, tx, routerID, in); err != nil {
		return ImportResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ImportResult{}, err
	}
	return res, nil
}

// ImportUsage applies a backup archive's consumption alone to one router
// (#149): the hub's backup, every core's days merged, which the owner's
// phone reads now and then so that the Conso tab at home has the relay's
// days too. Names, approvals and the closed Wi-Fi are left as they are.
// It returns the months and days read.
func ImportUsage(ctx context.Context, db *DB, routerID string, archive []byte) (months, days int, err error) {
	in, err := backup.Read(archive)
	if err != nil {
		return 0, 0, err
	}
	tx, err := db.sql.BeginTx(ctx, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if months, days, err = importOthersUsage(ctx, tx, routerID, in); err != nil {
		return 0, 0, err
	}
	return months, days, tx.Commit()
}

// importOthersUsage keeps a backup's consumption as another core's (#149):
// apart from this core's own (usage_others, usage_daily_others), each month
// and day its larger figure; the Conso tab merges it with this core's own by
// the hub's rule (domain.MergeUsage; backup.Merge says why: never a sum).
// Written into this core's own figures, the samples that follow would add
// to a day the backup had already counted.
func importOthersUsage(ctx context.Context, tx *sql.Tx, routerID string, in backup.Archive) (months, days int, err error) {
	for _, u := range in.Usage {
		m, err := domain.ParseMAC(u.MAC)
		if err != nil || u.Bytes < 0 {
			continue
		}
		if err := keepOthersMonth(ctx, tx, routerID, m.String(), u.Month, uint64(u.Bytes), 0, 0); err != nil {
			return 0, 0, fmt.Errorf("import usage %s %s: %w", m, u.Month, err)
		}
		months++
	}
	for _, d := range in.Daily {
		m, err := domain.ParseMAC(d.MAC)
		if err != nil || d.Bytes < 0 || d.Sent < 0 || d.Received < 0 {
			continue
		}
		day := domain.DayUsage{Day: d.Day, Bytes: uint64(d.Bytes), Sent: uint64(d.Sent), Received: uint64(d.Received)}
		if err := keepOthersDay(ctx, tx, routerID, m.String(), day); err != nil {
			return 0, 0, fmt.Errorf("import daily usage %s %s: %w", m, d.Day, err)
		}
		days++
	}
	return months, days, nil
}
