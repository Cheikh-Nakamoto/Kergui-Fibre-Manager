package mobilecore

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/controller/httpapi"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/httpkit"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// homeParts are the reads GET /api/home answers in one call (#154): what the
// Appareils and Wi-Fi tabs show, read at their first display and on a
// pull-to-refresh. The consumption sample is not one of them (#155): it has
// its own timer. Each route stays on its own for the reads that follow, at
// each data's own pace.
var homeParts = []string{
	"/api/devices",
	"/api/blocked",
	"/api/wifi/blocked",
	"/api/wifi/lock",
	"/api/wifi/ssids",
}

// homePartJSON is one read in /api/home's answer: the status and the body
// the route alone would have answered.
type homePartJSON struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

// home answers GET /api/home: {"parts": {"/api/devices": {"status", "body"},
// ...}}, each part run through h as the route alone (the core's marks on the
// devices included), one after the other within one call to the core, which
// holds the box for it. Several parts read the same pages of the box (the
// Wi-Fi rule table, the firewall list, the Wi-Fi clients): the page cache
// reads each once. A box found gone answers the remaining parts at once, as
// a call waiting behind it would be (Request). It is 200 whatever the parts
// answered: the app takes each part as that route's answer.
func (c *Core) home(w http.ResponseWriter, r *http.Request, h http.Handler) {
	start := time.Now()
	// One pass: a page read for one part serves the others, however long
	// the box takes (port.OnePass).
	ctx, box := httpkit.CountRequests(port.OnePass(r.Context()))
	parts := make(map[string]homePartJSON, len(homeParts))
	gone := false
	for _, path := range homeParts {
		if gone {
			parts[path] = homePartJSON{Status: http.StatusBadGateway, Body: json.RawMessage(boxGoneBefore)}
			continue
		}
		sub, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://core.local"+path, http.NoBody)
		if err != nil {
			httpapi.WriteError(w, c.log, err)
			return
		}
		rec := &recorder{header: http.Header{}, status: http.StatusOK}
		h.ServeHTTP(rec, sub)
		body := rec.body.String()
		if !json.Valid([]byte(body)) {
			b, _ := json.Marshal(map[string]string{"error": body})
			body = string(b)
		}
		parts[path] = homePartJSON{Status: rec.status, Body: json.RawMessage(body)}
		gone = rec.status == http.StatusBadGateway && boxGone(body)
	}
	c.log.Infof("HTTP GET /api/home -> 200 (%s, %s)", time.Since(start).Round(time.Millisecond), httpapi.BoxRequests(box.N()))
	writeJSONResponse(w, http.StatusOK, map[string]any{"parts": parts})
}
