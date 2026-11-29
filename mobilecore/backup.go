package mobilecore

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/backup"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// GET /api/export (owner request, 2026-11-23): the phone's own backup, the
// same archive as `kergui export`, base64 in {"archive", "name"}: the app
// shares it (Drive, Files, WhatsApp) and imports it again on a new phone.
// boxId is the box the core points at, as the hub keys the household's
// backup (issue #89: the app sends it there and fetches it back).
//
// The phone runs the closed Wi-Fi, so its backup also says it (RFC-007 D10):
// for each device, authorised or not and « déconnecté du Wi-Fi » or not, on
// the box the core points at; and wifi.csv, the household's reservation
// (reserved or not, the networks, since when), once it was ever set. Never
// an add window.
func (c *Core) exportBackup(w http.ResponseWriter, r *http.Request) {
	archive, err := c.backupArchive(r.Context())
	if err != nil {
		writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	name := "kergui-sauvegarde-" + c.clock.Now().Format("2006-01-02") + ".zip"
	c.log.Infof("core: sauvegarde créée (%d octets)", len(archive))
	writeJSONResponse(w, http.StatusOK, map[string]string{
		"archive": base64.StdEncoding.EncodeToString(archive),
		"name":    name,
		"boxId":   c.boxID(),
	})
}

func (c *Core) backupArchive(ctx context.Context) ([]byte, error) {
	a, err := sqlite.ExportArchive(ctx, c.db)
	if err != nil {
		return nil, err
	}
	box := c.boxID()
	approved, _ := c.approvals.get(box)
	cut, err := c.wifiLock.WiFiCutMACs(ctx, box)
	if err != nil {
		return nil, err
	}
	isCut := func(mac string) bool {
		return slices.ContainsFunc(cut, func(m domain.MAC) bool { return lowerMAC(m) == mac })
	}
	for i, d := range a.Devices {
		a.Devices[i].Approved = flagOf(slices.Contains(approved.MACs, d.MAC))
		a.Devices[i].WiFiCut = flagOf(isCut(d.MAC))
	}
	intent, err := c.wifiLock.WiFiLockIntent(ctx, box)
	if err != nil {
		return nil, err
	}
	if intent.Closed || !intent.Since.IsZero() || len(intent.HouseholdAPs)+len(intent.VisitorAPs) > 0 {
		wifi := &backup.WiFi{
			Closed: intent.Closed, HouseholdAPs: intent.HouseholdAPs, VisitorAPs: intent.VisitorAPs,
			VisitorsClosed: intent.VisitorsClosed,
		}
		if !intent.Since.IsZero() {
			wifi.Since = intent.Since.Unix()
		}
		a.WiFi = wifi
	}
	return a.Bytes()
}

func flagOf(b bool) backup.Flag {
	if b {
		return backup.Yes
	}
	return backup.No
}

func lowerMAC(m domain.MAC) string {
	s, _ := canonicalMAC(m.String())
	return s
}

// restoreWiFi applies a backup's reservation (RFC-007 D10) to the box the
// core points at, when it is later than this phone's own (a new phone has
// none) and no add window runs here. It is the intent only: the box is not
// written, so a restore never closes it — a Wi-Fi the backup says reserved
// and the box says open shows « trouvé ouvert », and the household reserves
// it again if it wants. No window is restored. It reports whether the
// household's Wi-Fi is now reserved by the backup's word.
func (c *Core) restoreWiFi(ctx context.Context, box string, w *backup.WiFi) (bool, error) {
	if w == nil {
		return false, nil
	}
	cur, err := c.wifiLock.WiFiLockIntent(ctx, box)
	if err != nil {
		return false, err
	}
	var since time.Time
	if w.Since > 0 {
		since = time.Unix(w.Since, 0)
	}
	if !cur.WindowUntil.IsZero() || !cur.Since.IsZero() && !since.After(cur.Since) {
		return false, nil
	}
	err = c.wifiLock.SaveWiFiLockIntent(ctx, box, domain.WiFiLockIntent{
		Closed: w.Closed, HouseholdAPs: w.HouseholdAPs, VisitorAPs: w.VisitorAPs,
		VisitorsClosed: w.VisitorsClosed, Since: since,
	})
	return err == nil && w.Closed, err
}

// POST /api/import (owner request, 2026-11-23): a backup — made by the app
// (GET /api/export) or by `kergui export` on the PC — a zip of appareils.csv and conso.csv, sent base64 in
// {"archive": "…"} — applied to the box the core points at. The backup's
// names and notes win; a device it says is authorised is (in a backup that
// does not say, a device it names, as a name given in the app); its
// « déconnecté du Wi-Fi » flags are set, and its reservation applies as
// restoreWiFi says. Nothing is written on the box (RFC-007 D10). The answer
// adds "approved" and "wifi_reserved". The box's password is never in it.
func (c *Core) importBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Archive string `json:"archive"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&req); err != nil {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	raw, err := base64.StdEncoding.DecodeString(req.Archive)
	if err != nil || len(raw) == 0 {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "archive: not base64", "code": "bad_backup"})
		return
	}
	box := c.boxID()
	if box == "" {
		writeJSONResponse(w, http.StatusConflict, map[string]string{"error": "no box configured", "code": "no_box"})
		return
	}
	res, err := sqlite.ImportBackup(r.Context(), c.db, box, raw)
	if errors.Is(err, sqlite.ErrBadBackup) {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "bad_backup"})
		return
	}
	if err != nil {
		writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	c.approvals.approve(box, res.ApprovedMACs...)
	ctx := r.Context()
	for _, raw := range res.CutMACs {
		if m, err := domain.ParseMAC(raw); err == nil {
			if err := c.wifiLock.SetWiFiCut(ctx, box, m, true); err != nil {
				writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
				return
			}
		}
	}
	reserved, err := c.restoreWiFi(ctx, box, res.WiFi)
	if err != nil {
		writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	c.log.Infof("core: sauvegarde importée : %d appareils (%d nommés, %d autorisés), %d mois de conso", res.Devices, res.Named, len(res.ApprovedMACs), res.Usage)
	if reserved {
		c.log.Infof("core: la sauvegarde dit le Wi-Fi réservé à la maison ; Kergui ne le réserve pas de lui-même")
	}
	writeJSONResponse(w, http.StatusOK, struct {
		sqlite.ImportResult
		Approved     int  `json:"approved"`
		WiFiReserved bool `json:"wifi_reserved"`
	}{res, len(res.ApprovedMACs), reserved})
}
