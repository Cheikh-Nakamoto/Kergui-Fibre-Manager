package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/handler"
)

// TestCatalogue_PublicRouteAndPurchasePageFollowTheBackOffice (issue #162):
// a price edited from the back-office is what the public catalogue, the
// purchase page and the checkout use at once; a pass off sale is neither
// listed nor sold; the ratio follows the monthly prices.
func TestCatalogue_PublicRouteAndPurchasePageFollowTheBackOffice(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for code, edit := range map[string]domain.PassEdit{
		"max_1m":   {PriceXOF: 100, Days: 30, OnSale: true},
		"max_3m":   {PriceXOF: 5700, Days: 90, OnSale: false},
		"basic_1m": {PriceXOF: 700, Days: 31, OnSale: true},
	} {
		if _, _, err := e.svc.EditPass(ctx, code, edit, ""); err != nil {
			t.Fatal(err)
		}
	}

	st, body, _ := e.do("GET", "/licensing/v1/passes", "", nil)
	list, _ := body["passes"].([]any)
	if st != 200 || len(list) != 5 {
		t.Fatalf("passes = %d %v", st, body)
	}
	prices := map[string]float64{}
	for _, raw := range list {
		p := raw.(map[string]any)
		prices[p["code"].(string)] = p["priceXof"].(float64)
		if p["code"] == "basic_1m" && p["days"] != float64(31) {
			t.Errorf("basic_1m days = %v", p["days"])
		}
	}
	if _, listed := prices["max_3m"]; listed || prices["max_1m"] != 100 || prices["basic_1m"] != 700 {
		t.Fatalf("prices %v", prices)
	}
	if rate, _ := body["upgradeRate"].(map[string]any); rate["basicXof"] != float64(700) || rate["maxXof"] != float64(100) {
		t.Fatalf("upgradeRate = %v", body["upgradeRate"])
	}

	page := e.getBuy("?pass=max_3m")
	if strings.Contains(page.body, `value="max_3m"`) || !strings.Contains(page.body, "100 F CFA") || strings.Contains(page.body, "2 000 F CFA") {
		t.Fatalf("purchase page:\n%s", page.body)
	}
	got := e.postBuy(page, buyForm(phone, box, "max_3m"), nil)
	if got.status != http.StatusConflict || !strings.Contains(got.body, "plus proposé") {
		t.Fatalf("off-sale purchase = %d\n%s", got.status, got.body)
	}
	tok := e.signIn()
	if st, body, _ := e.do("POST", "/licensing/v1/checkout", tok, map[string]any{"boxId": box, "pass": "max_3m"}); st != http.StatusConflict || errCode(body) != handler.CodePassNotOnSale {
		t.Fatalf("app checkout off sale = %d %v", st, body)
	}
	got = e.postBuy(e.getBuy(""), buyForm(phone, box, "max_1m"), nil)
	if got.status != http.StatusSeeOther || len(e.gw.orders()) == 0 || e.gw.orders()[len(e.gw.orders())-1] != 100 {
		t.Fatalf("checkout at the new price = %d, gateway %v", got.status, e.gw.orders())
	}
}
