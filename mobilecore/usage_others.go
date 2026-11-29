package mobilecore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/persistence/sqlite"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

// POST /api/usage/others (#149): what the other Kergui cores measured on
// this box, for the Conso tab to show one truth at home and away. The app
// hands over either the relay's answer to GET /api/usage, read through the
// hub ({"usage": [...]}, its days included), or the hub's backup of the box
// ({"archive": "<base64 zip>"}: every core's days, merged on the hub). Only
// the consumption is read; it is kept apart from what this phone measures,
// each month and day its larger figure, and GET /api/usage merges the two
// by the hub's rule (domain.MergeUsage): a day both saw counts once.
// Nothing reaches the box. Answers {"months", "days"}: what was read.
func (c *Core) usageOthers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Usage   []domain.Usage `json:"usage"`
		Archive string         `json:"archive"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 24<<20)).Decode(&req); err != nil {
		writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	box := c.boxID()
	if box == "" {
		writeJSONResponse(w, http.StatusConflict, map[string]string{"error": "no box configured", "code": "no_box"})
		return
	}
	var months, days int
	if req.Archive != "" {
		raw, err := base64.StdEncoding.DecodeString(req.Archive)
		if err != nil || len(raw) == 0 {
			writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": "archive: not base64", "code": "bad_backup"})
			return
		}
		months, days, err = sqlite.ImportUsage(r.Context(), c.db, box, raw)
		if errors.Is(err, sqlite.ErrBadBackup) {
			writeJSONResponse(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "bad_backup"})
			return
		}
		if err != nil {
			writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
	}
	if len(req.Usage) > 0 {
		if err := c.usage.RecordOthers(r.Context(), box, c.clock.Now(), req.Usage); err != nil {
			writeJSONResponse(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		for _, u := range req.Usage {
			months++
			days += len(u.Days)
		}
	}
	writeJSONResponse(w, http.StatusOK, map[string]int{"months": months, "days": days})
}
