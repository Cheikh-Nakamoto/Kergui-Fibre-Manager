package e2e

import (
	"context"
	"fmt"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin"
	licensingdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// TestE2E_Catalogue is issue #162 through the whole hub: a platform admin
// lowers Max 1 month to 100 F from the back-office for a real test payment.
// The next order is opened at 100 F, the public catalogue says so, an order
// opened before is credited with its own price and days, each edit is in
// the action log with its reason, and what the rules forbid is refused.
func TestE2E_Catalogue(t *testing.T) {
	local := fmt.Sprintf("77%07d", mathrand.IntN(10_000_000))
	number := "+221" + local
	naboo := newFakeNabooPay(t)
	w := newWorldWith(t, fastTimings, withPhoneOwner(number), withNabooPay(naboo))
	box := "CAT" + local

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv(testDatabaseEnv))
	if err != nil {
		t.Fatal(err)
	}
	// Closed after the reset below (cleanups run last-in, first-out).
	t.Cleanup(pool.Close)
	// The catalogue is one table every test of the database shares: start
	// from, and leave, the RFC-006 list.
	reset := func() {
		for _, p := range licensingdomain.DefaultCatalogue() {
			if _, err := pool.Exec(context.Background(), `UPDATE hub_licensing_passes
				SET price_xof = $2, days = $3, on_sale = true, updated_at = NULL, updated_by = NULL WHERE code = $1`,
				p.Code, p.PriceXOF, p.Days); err != nil {
				t.Errorf("catalogue reset: %v", err)
			}
		}
	}
	reset()
	t.Cleanup(reset)

	route := "/api/v1/admin/catalogue"
	put := func(code string) string { return route + "/" + code }
	edit := func(price, days int, onSale bool, reason string) map[string]any {
		return map[string]any{"priceXof": price, "days": days, "onSale": onSale, "reason": reason}
	}

	// Platform administrators only.
	anon := &ownerApp{t: t, hub: w.hub}
	if code, _ := anon.call(http.MethodGet, route, nil); code != http.StatusUnauthorized {
		t.Fatalf("GET catalogue anonymously = %d", code)
	}
	if code, _ := w.owner.call(http.MethodPut, put("max_1m"), edit(100, 30, true, "moi-même")); code != http.StatusForbidden {
		t.Fatalf("PUT catalogue as the owner = %d", code)
	}
	email, password := "catalogue-"+local+"@kergui.test", "a-long-admin-password"
	if _, err := admin.CreateAdmin(ctx, pool, email, password); err != nil {
		t.Fatal(err)
	}
	ops := &ownerApp{t: t, hub: w.hub}
	code, body := ops.call(http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": password})
	if code != http.StatusOK {
		t.Fatalf("admin login = %d %v", code, body)
	}
	ops.token = str(body, "accessToken")

	// The page: the six passes as the hub sold them, and the bounds.
	code, body = ops.call(http.MethodGet, route, nil)
	passes, _ := body["passes"].([]any)
	if code != http.StatusOK || len(passes) != 6 || body["editable"] != true {
		t.Fatalf("GET catalogue = %d %v", code, body)
	}
	if b, _ := body["bounds"].(map[string]any); b["minPriceXof"] != float64(100) || b["maxDays"] != float64(730) {
		t.Fatalf("bounds %v", body["bounds"])
	}
	for i, want := range licensingdomain.DefaultCatalogue() {
		p := passes[i].(map[string]any)
		if str(p, "code") != want.Code || p["priceXof"] != float64(want.PriceXOF) || p["days"] != float64(want.Days) || p["onSale"] != true {
			t.Errorf("pass %d = %v, want %+v", i, p, want)
		}
	}

	// An order opened before the change, at 2 000 F for 30 days.
	svc := w.app.Licensing().Service
	before, err := svc.Checkout(ctx, usecase.CheckoutInput{Phone: number, BoxID: box + "A", PassCode: "max_1m"})
	if err != nil || naboo.price(before.OrderID) != 2000 {
		t.Fatalf("order before = %+v %v", before, err)
	}

	// 100 F for a test payment, and 7 days.
	code, body = ops.call(http.MethodPut, put("max_1m"), edit(100, 7, true, "paiement test NabooPay en production"))
	if code != http.StatusOK || body["changed"] != true {
		t.Fatalf("PUT max_1m = %d %v", code, body)
	}
	if p := body["passes"].([]any)[3].(map[string]any); p["priceXof"] != float64(100) || p["days"] != float64(7) || str(p, "updatedBy") != email || str(p, "updatedAt") == "" {
		t.Fatalf("edited pass %v", p)
	}
	waitForRow(t, 10*time.Second, `SELECT count(*) FROM audit_logs WHERE action = 'CATALOGUE_PASS_EDITED' AND target_type = 'catalogue'
		AND metadata->>'pass' = 'max_1m' AND metadata->>'reason' = 'paiement test NabooPay en production'
		AND (metadata->'before'->>'priceXof')::int = 2000 AND (metadata->'after'->>'priceXof')::int = 100
		AND metadata->>'summary' LIKE 'Max 1 mois : prix 2%'`)

	// The public catalogue and the next order follow at once.
	code, body = anon.call(http.MethodGet, "/licensing/v1/passes", nil)
	var price float64
	for _, raw := range body["passes"].([]any) {
		if p := raw.(map[string]any); str(p, "code") == "max_1m" {
			price = p["priceXof"].(float64)
		}
	}
	if code != http.StatusOK || price != 100 {
		t.Fatalf("public catalogue = %d %v", code, body)
	}
	after, err := svc.Checkout(ctx, usecase.CheckoutInput{Phone: number, BoxID: box + "B", PassCode: "max_1m"})
	if err != nil || naboo.price(after.OrderID) != 100 {
		t.Fatalf("order after = %+v %v (NabooPay asked for %d F)", after, err, naboo.price(after.OrderID))
	}

	// The order opened before is paid now: 30 days, 2 000 F.
	naboo.pay(before.OrderID)
	if ok, err := svc.SettleOrder(ctx, before.OrderID); !ok || err != nil {
		t.Fatalf("settle the old order: %v %v", ok, err)
	}
	var (
		days   int
		amount int64
		until  time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT p.days, p.amount_xof, s.expires_at FROM hub_licensing_payments p
		JOIN hub_licensing_subscriptions s ON s.account_id = p.account_id AND s.box_id = p.box_id
		WHERE p.provider = 'naboopay' AND p.provider_ref = $1`, before.OrderID).Scan(&days, &amount, &until); err != nil {
		t.Fatal(err)
	}
	if days != 30 || amount != 2000 || until.Before(time.Now().Add(29*24*time.Hour)) {
		t.Fatalf("old order credited: %d days, %d F, until %v", days, amount, until)
	}

	// Refused: out of bounds, no reason, an unknown code, the last pass on
	// sale of a tier.
	for _, tc := range []struct {
		code   string
		body   map[string]any
		status int
	}{
		{"max_1m", edit(99, 30, true, "trop bas"), http.StatusBadRequest},
		{"max_1m", edit(1_000_001, 30, true, "trop haut"), http.StatusBadRequest},
		{"max_1m", edit(2000, 0, true, "zéro jour"), http.StatusBadRequest},
		{"max_1m", edit(2000, 731, true, "trop long"), http.StatusBadRequest},
		{"max_1m", edit(2000, 30, true, ""), http.StatusBadRequest},
		{"max_1m", map[string]any{"priceXof": 2000, "reason": "incomplet"}, http.StatusBadRequest},
		{"max_6m", edit(2000, 30, true, "inconnu"), http.StatusNotFound},
	} {
		if code, body := ops.call(http.MethodPut, put(tc.code), tc.body); code != tc.status {
			t.Errorf("PUT %s %v = %d %v, want %d", tc.code, tc.body, code, body, tc.status)
		}
	}
	for _, c := range []string{"basic_3m", "basic_12m"} {
		if code, body := ops.call(http.MethodPut, put(c), edit(1850, 90, false, "test hors vente")); code != http.StatusOK {
			t.Fatalf("PUT %s off sale = %d %v", c, code, body)
		}
	}
	if code, body := ops.call(http.MethodPut, put("basic_1m"), edit(650, 30, false, "dernier Basic")); code != http.StatusConflict || catalogueErr(body) != admin.CodeCatalogueOnSale {
		t.Fatalf("last Basic off sale = %d %v", code, body)
	}
	// Off sale: no longer sold, nor listed.
	if _, err := svc.Checkout(ctx, usecase.CheckoutInput{Phone: number, BoxID: box + "C", PassCode: "basic_3m"}); err == nil {
		t.Fatal("an order was opened for a pass off sale")
	}
	// Three edits accepted, three in the log; none of the refused ones.
	waitForRow(t, 10*time.Second, `SELECT count(*) - 2 FROM audit_logs WHERE action = 'CATALOGUE_PASS_EDITED'
		AND actor_id = (SELECT id FROM users WHERE email = $1)`, email)
	if n := countRows(t, `SELECT count(*) FROM audit_logs WHERE action = 'CATALOGUE_PASS_EDITED' AND actor_id = (SELECT id FROM users WHERE email = $1)`, email); n != 3 {
		t.Fatalf("%d edits logged, want the 3 accepted", n)
	}
}

func catalogueErr(body map[string]any) string {
	e, _ := body["error"].(map[string]any)
	return str(e, "code")
}
