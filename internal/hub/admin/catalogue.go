package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	kernelauth "github.com/agile-factory/kernel/kernel/auth"
	kernelerrors "github.com/agile-factory/kernel/kernel/errors"
	"github.com/agile-factory/kernel/kernel/response"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
	licdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	licusecase "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// The passes' catalogue (issue #162), the « Catalogue » page:
//
//	GET /api/v1/admin/catalogue
//	PUT /api/v1/admin/catalogue/{code} {priceXof, days, onSale, reason}
//
// The six passes keep their code, tier and term; their price, days and
// « en vente » change here, without a redeploy. The licensing module owns
// the rules (bounds, one pass on sale per tier) and the table; this module
// reads the table for the page and logs each edit. Orders already opened
// keep their price and days. Google Play's prices are set in the Play
// Console, not here.

// CatalogueEditor is the licensing module's catalogue: its Service.
type CatalogueEditor interface {
	Catalogue(ctx context.Context) (licdomain.Catalogue, error)
	EditPass(ctx context.Context, code string, e licdomain.PassEdit, by string) (before, after licdomain.Pass, err error)
}

var _ CatalogueEditor = (*licusecase.Service)(nil)

// cataloguePass is one row of the page.
type cataloguePass struct {
	Code      string     `json:"code"`
	Tier      string     `json:"tier"`
	Term      string     `json:"term"`
	Days      int        `json:"days"`
	PriceXOF  int64      `json:"priceXof"`
	OnSale    bool       `json:"onSale"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	// UpdatedBy is the e-mail of the administrator who last edited it.
	UpdatedBy string `json:"updatedBy,omitempty"`
}

type catalogueBounds struct {
	MinPriceXOF int64 `json:"minPriceXof"`
	MaxPriceXOF int64 `json:"maxPriceXof"`
	MinDays     int   `json:"minDays"`
	MaxDays     int   `json:"maxDays"`
}

func (m *Module) cataloguePasses(ctx context.Context) ([]cataloguePass, error) {
	rows, err := m.cfg.Pool.Query(ctx, `
		SELECT p.code, p.tier, p.term, p.days, p.price_xof, p.on_sale, p.updated_at, COALESCE(u.email, '')
		FROM hub_licensing_passes p LEFT JOIN users u ON u.id = p.updated_by
		ORDER BY p.position`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cataloguePass{}
	for rows.Next() {
		var p cataloguePass
		if err := rows.Scan(&p.Code, &p.Tier, &p.Term, &p.Days, &p.PriceXOF, &p.OnSale, &p.UpdatedAt, &p.UpdatedBy); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// catalogueView is the page: the passes, the bounds of an edit and the
// Basic → Max ratio the current monthly prices give.
func (m *Module) catalogueView(ctx context.Context) (map[string]any, error) {
	passes, err := m.cataloguePasses(ctx)
	if err != nil {
		return nil, err
	}
	var basic, maxi int64
	for _, p := range passes {
		switch p.Code {
		case "basic_1m":
			basic = p.PriceXOF
		case "max_1m":
			maxi = p.PriceXOF
		}
	}
	return map[string]any{
		"passes": passes,
		"bounds": catalogueBounds{
			MinPriceXOF: licdomain.MinPriceXOF, MaxPriceXOF: licdomain.MaxPriceXOF,
			MinDays: licdomain.MinPassDays, MaxDays: licdomain.MaxPassDays,
		},
		"upgradeRate": map[string]int64{"basicXof": basic, "maxXof": maxi},
		"editable":    m.cfg.Catalogue != nil,
	}, nil
}

func (m *Module) getCatalogue(w http.ResponseWriter, r *http.Request) {
	out, err := m.catalogueView(r.Context())
	if err != nil {
		response.Error(w, kernelerrors.WrapDBError(err))
		return
	}
	response.JSON(w, http.StatusOK, out)
}

type catalogueEdit struct {
	PriceXOF *int64 `json:"priceXof"`
	Days     *int   `json:"days"`
	OnSale   *bool  `json:"onSale"`
	Reason   string `json:"reason"`
}

// Error codes of an edit the page tells apart.
const (
	CodeCataloguePrice  = "CATALOGUE_PRICE"
	CodeCatalogueDays   = "CATALOGUE_DAYS"
	CodeCatalogueOnSale = "CATALOGUE_LAST_ON_SALE"
)

func (m *Module) putCatalogue(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if m.cfg.Catalogue == nil {
		response.Error(w, kernelerrors.New("SERVICE_UNAVAILABLE", "licensing is not enabled on this hub", http.StatusServiceUnavailable, nil))
		return
	}
	code := r.PathValue("code")
	if _, _, err := licdomain.ParsePassCode(code); err != nil {
		response.Error(w, kernelerrors.NotFound("no such pass"))
		return
	}
	var req catalogueEdit
	if !decode(w, r, &req) {
		return
	}
	if req.PriceXOF == nil || req.Days == nil || req.OnSale == nil {
		response.Error(w, kernelerrors.BadRequest("priceXof, days and onSale are required"))
		return
	}
	reason, ok := reasonOf(w, req.Reason)
	if !ok {
		return
	}
	before, after, err := m.cfg.Catalogue.EditPass(ctx, code,
		licdomain.PassEdit{PriceXOF: *req.PriceXOF, Days: *req.Days, OnSale: *req.OnSale},
		kernelauth.UserIDFromContext(ctx))
	switch {
	case errors.Is(err, licdomain.ErrPassPrice):
		response.Error(w, kernelerrors.New(CodeCataloguePrice, fmt.Sprintf("the price is %d to %d F, in whole francs",
			licdomain.MinPriceXOF, licdomain.MaxPriceXOF), http.StatusBadRequest, err))
		return
	case errors.Is(err, licdomain.ErrPassDays):
		response.Error(w, kernelerrors.New(CodeCatalogueDays, fmt.Sprintf("a pass lasts %d to %d days",
			licdomain.MinPassDays, licdomain.MaxPassDays), http.StatusBadRequest, err))
		return
	case errors.Is(err, licdomain.ErrLastOnSale):
		response.Error(w, kernelerrors.New(CodeCatalogueOnSale, "at least one pass of each tier stays on sale",
			http.StatusConflict, err))
		return
	case errors.Is(err, licdomain.ErrUnknownPass):
		response.Error(w, kernelerrors.NotFound("no such pass"))
		return
	case err != nil:
		response.Error(w, kernelerrors.WrapDBError(err))
		return
	}
	if before != after {
		actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
			Kind: actionlog.KindCatalogueEdited, TargetType: actionlog.TargetCatalogue,
			Reason: reason, Summary: catalogueSummary(before, after),
			Details: map[string]any{
				"pass":   code,
				"before": map[string]any{"priceXof": before.PriceXOF, "days": before.Days, "onSale": before.OnSale},
				"after":  map[string]any{"priceXof": after.PriceXOF, "days": after.Days, "onSale": after.OnSale},
			},
		})
	}
	out, err := m.catalogueView(ctx)
	if err != nil {
		response.Error(w, kernelerrors.WrapDBError(err))
		return
	}
	out["changed"] = before != after
	response.JSON(w, http.StatusOK, out)
}

// catalogueSummary says what changed, as the log shows it:
// « Max 1 mois : prix 2 000 F → 2 500 F ».
func catalogueSummary(before, after licdomain.Pass) string {
	var parts []string
	if before.PriceXOF != after.PriceXOF {
		parts = append(parts, fmt.Sprintf("prix %s → %s", francs(before.PriceXOF), francs(after.PriceXOF)))
	}
	if before.Days != after.Days {
		parts = append(parts, fmt.Sprintf("%d → %d jours", before.Days, after.Days))
	}
	if before.OnSale != after.OnSale {
		parts = append(parts, map[bool]string{true: "remis en vente", false: "retiré de la vente"}[after.OnSale])
	}
	return passName(after) + " : " + strings.Join(parts, ", ")
}

// passName is « Max 1 mois ».
func passName(p licdomain.Pass) string {
	tier := map[licdomain.Tier]string{licdomain.TierBasic: "Basic", licdomain.TierMax: "Max"}[p.Tier]
	term := map[licdomain.Term]string{
		licdomain.Term1Month: "1 mois", licdomain.Term3Months: "3 mois", licdomain.Term12Months: "12 mois",
	}[p.Term]
	return tier + " " + term
}

// francs writes 20000 as « 20 000 F ».
func francs(n int64) string {
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteRune(' ')
		}
		b.WriteRune(r)
	}
	return b.String() + " F"
}
