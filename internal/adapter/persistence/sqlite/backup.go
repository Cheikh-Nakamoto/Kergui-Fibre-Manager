package sqlite

import (
	"context"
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

	urows, err := db.sql.QueryContext(ctx, `SELECT mac, period, bytes FROM usage`)
	if err != nil {
		return backup.Archive{}, fmt.Errorf("export usage: %w", err)
	}
	usage := map[[2]string]int64{}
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

	// The days (#139): a device's day under several routers keeps the
	// larger figure, as a month does.
	drows, err := db.sql.QueryContext(ctx, `SELECT mac, day, bytes, sent, received FROM usage_daily`)
	if err != nil {
		return backup.Archive{}, fmt.Errorf("export daily usage: %w", err)
	}
	days := map[[2]string]backup.Day{}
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
// earliest; a month's consumption keeps the larger figure, since both sides
// measured the same box.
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
	for _, u := range in.Usage {
		m, err := domain.ParseMAC(u.MAC)
		if err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usage (router_id, mac, period, bytes) VALUES (?,?,?,?)
ON CONFLICT(router_id, mac, period) DO UPDATE SET bytes = MAX(usage.bytes, excluded.bytes)`,
			routerID, m.String(), u.Month, u.Bytes); err != nil {
			return ImportResult{}, fmt.Errorf("import usage %s %s: %w", m, u.Month, err)
		}
		res.Usage++
	}
	// The days (#139): a day keeps the larger figure of the two sides, never
	// their sum (backup.Merge says why), with that side's sent / received;
	// the month is then raised to the sum of its days, so a day only the
	// backup measured is in the month too.
	months := map[[2]string]bool{}
	for _, d := range in.Daily {
		m, err := domain.ParseMAC(d.MAC)
		if err != nil {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usage_daily (router_id, mac, day, bytes, sent, received) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac, day) DO UPDATE SET
  bytes    = MAX(usage_daily.bytes, excluded.bytes),
  sent     = CASE WHEN excluded.bytes > usage_daily.bytes THEN excluded.sent ELSE usage_daily.sent END,
  received = CASE WHEN excluded.bytes > usage_daily.bytes THEN excluded.received ELSE usage_daily.received END`,
			routerID, m.String(), d.Day, d.Bytes, d.Sent, d.Received); err != nil {
			return ImportResult{}, fmt.Errorf("import daily usage %s %s: %w", m, d.Day, err)
		}
		months[[2]string{m.String(), d.Day[:7]}] = true
		res.Days++
	}
	for k := range months {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usage (router_id, mac, period, bytes)
SELECT ?1, ?2, ?3, SUM(bytes) FROM usage_daily WHERE router_id = ?1 AND mac = ?2 AND substr(day, 1, 7) = ?3
ON CONFLICT(router_id, mac, period) DO UPDATE SET bytes = MAX(usage.bytes, excluded.bytes)`,
			routerID, k[0], k[1]); err != nil {
			return ImportResult{}, fmt.Errorf("import usage %s %s: %w", k[0], k[1], err)
		}
	}
	if err := tx.Commit(); err != nil {
		return ImportResult{}, err
	}
	return res, nil
}
