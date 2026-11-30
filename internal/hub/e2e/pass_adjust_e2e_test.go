package e2e

import (
	"context"
	"fmt"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin"
	licensingdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
)

// TestE2E_PassAdjust is issue #163: from a household's page an admin
// corrects a box's running pass (moves its end earlier or later, changes
// Basic ↔ Max with or without converting the time left, stops it). Each
// correction is in the action log with the pass before and after and the
// reason, the household's phone gets a push, the next token says what the
// pass is now, no payment is written, and the renewal figures do not move.
// A lifetime pass is refused (it has its own « Retirer »), and so is anyone
// but a platform administrator.
func TestE2E_PassAdjust(t *testing.T) {
	local := fmt.Sprintf("77%07d", mathrand.IntN(10_000_000))
	number := "+221" + local
	w := newWorldWith(t, fastTimings, withPhoneOwner(number))
	box1, box2 := "PA"+local+"A", "PA"+local+"B"

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, os.Getenv(testDatabaseEnv))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var accountID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM hub_licensing_accounts WHERE phone = $1`, number).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	token := "ExponentPushToken[pa-" + local + "]"
	if code, body := w.owner.call(http.MethodPut, w.owner.tenantPath("push-tokens"),
		map[string]any{"token": token, "platform": "android"}); code != http.StatusNoContent {
		t.Fatalf("PUT push-tokens = %d %v", code, body)
	}

	base := "/api/v1/admin/households/" + w.owner.tenantID + "/passes/"
	adjust := base + "adjust"
	anon := &ownerApp{t: t, hub: w.hub}
	stop := map[string]any{"boxId": box1, "stop": true, "reason": "moi-même"}
	if code, _ := anon.call(http.MethodPost, adjust, stop); code != http.StatusUnauthorized {
		t.Fatalf("adjust anonymously = %d, want 401", code)
	}
	if code, _ := w.owner.call(http.MethodPost, adjust, stop); code != http.StatusForbidden {
		t.Fatalf("adjust as the owner = %d, want 403", code)
	}

	email, password := "padjust-"+local+"@kergui.test", "a-long-admin-password"
	if _, err := admin.CreateAdmin(ctx, pool, email, password); err != nil {
		t.Fatal(err)
	}
	ops := &ownerApp{t: t, hub: w.hub}
	code, body := ops.call(http.MethodPost, "/api/v1/auth/login", map[string]string{"email": email, "password": password})
	if code != http.StatusOK {
		t.Fatalf("admin login = %d %v", code, body)
	}
	ops.token = str(body, "accessToken")
	// The page gets the ratio a conversion uses, for its confirmation.
	code, body = ops.call(http.MethodGet, "/api/v1/admin/households/"+w.owner.tenantID, nil)
	if r, _ := body["upgradeRate"].(map[string]any); code != http.StatusOK || r["basicXof"] != float64(650) || r["maxXof"] != float64(2000) {
		t.Fatalf("household = %d, upgradeRate %v", code, body["upgradeRate"])
	}

	pushed := func(title, has string) {
		t.Helper()
		for _, p := range w.pusher.Pushed() {
			if p.Target.Token == token && p.Msg.Data["title"] == title && strings.Contains(p.Msg.Data["body"], has) {
				if p.Msg.Data["kind"] != "announcement" || p.Msg.Data["tenantId"] != w.owner.tenantID {
					t.Fatalf("push %q = %v", title, p.Msg.Data)
				}
				return
			}
		}
		t.Fatalf("no push %q saying %q to the household's phone", title, has)
	}
	app := &ownerApp{t: t, hub: w.hub, token: w.owner.session}
	tokenTier := func(boxID string) (string, bool) {
		t.Helper()
		code, body := app.call(http.MethodPost, "/licensing/v1/token", map[string]any{"boxId": boxID})
		if code != http.StatusOK {
			t.Fatalf("token = %d %v", code, body)
		}
		return str(body, "tier"), str(body, "token") != ""
	}
	at := func(body map[string]any, k string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, str(body, k))
		if err != nil {
			t.Fatalf("%s = %v: %v", k, body[k], err)
		}
		return v
	}
	ledger := func() int {
		return countRows(t, `SELECT count(*) FROM hub_licensing_renewals WHERE account_id = $1`, accountID)
	}
	payments := func() int {
		return countRows(t, `SELECT count(*) FROM hub_licensing_payments WHERE account_id = $1`, accountID)
	}
	renewed := func(month string) float64 {
		t.Helper()
		code, body := ops.call(http.MethodGet, "/api/v1/admin/passes/renewals?month="+month, nil)
		if code != http.StatusOK {
			t.Fatalf("renewals = %d %v", code, body)
		}
		n, _ := body["renewal"].(map[string]any)["renewed"].(float64)
		return n
	}

	// A Max pass of 30 days, given by hand (#98): its own payment, no renewal.
	code, body = ops.call(http.MethodPost, base+"renew", map[string]any{"boxId": box1, "tier": "max", "reason": "pass de départ"})
	if code != http.StatusOK {
		t.Fatalf("renew = %d %v", code, body)
	}
	first := at(body, "expiresAt")
	months := []string{time.Now().UTC().Format("2006-01"), first.UTC().Format("2006-01"),
		time.Now().UTC().AddDate(0, 2, 0).Format("2006-01"), time.Now().UTC().AddDate(0, 4, 0).Format("2006-01")}
	figures := map[string]float64{}
	for _, m := range months {
		figures[m] = renewed(m)
	}
	paid, renewals := payments(), ledger()

	// Refused: no reason, nothing to do, two things at once, an end that
	// is past, a conversion with no tier, a tier that is not paid.
	soon := time.Now().UTC().Add(5 * 24 * time.Hour).Truncate(time.Minute)
	for name, req := range map[string]map[string]any{
		"no reason":   {"boxId": box1, "stop": true, "reason": ""},
		"nothing":     {"boxId": box1, "reason": "rien"},
		"two at once": {"boxId": box1, "stop": true, "tier": "basic", "reason": "deux"},
		"past end":    {"boxId": box1, "expiresAt": time.Now().UTC().Add(-time.Hour).Format(time.RFC3339), "reason": "passé"},
		"convert":     {"boxId": box1, "convert": true, "reason": "convertir"},
		"free":        {"boxId": box1, "tier": "free", "reason": "gratuit"},
		"bad box":     {"boxId": "pas une box!", "stop": true, "reason": "box"},
		"bad date":    {"boxId": box1, "expiresAt": "demain", "reason": "date"},
	} {
		if code, body := ops.call(http.MethodPost, adjust, req); code != http.StatusBadRequest {
			t.Fatalf("%s = %d %v, want 400", name, code, body)
		}
	}

	// 1. The end, earlier then later.
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "expiresAt": soon.Format(time.RFC3339), "reason": "erreur de saisie"})
	if code != http.StatusOK || !at(body, "expiresAt").Equal(soon) || !at(body, "previousExpiresAt").Equal(first.Truncate(time.Microsecond)) ||
		str(body, "tier") != "max" || body["active"] != true || str(body, "kind") != "end" {
		t.Fatalf("end earlier = %d %v (was %v)", code, body, first)
	}
	if n, _ := body["notified"].(map[string]any)["sent"].(float64); n != 1 {
		t.Fatalf("notified = %v, want the household's phone", body["notified"])
	}
	pushed("Pass modifié", box1)
	later := time.Now().UTC().Add(60 * 24 * time.Hour).Truncate(time.Minute)
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "expiresAt": later.Format(time.RFC3339), "reason": "remboursement annulé"})
	if code != http.StatusOK || !at(body, "expiresAt").Equal(later) {
		t.Fatalf("end later = %d %v", code, body)
	}
	if tier, ok := tokenTier(box1); tier != "max" || !ok {
		t.Fatalf("token after the new end = %s %v", tier, ok)
	}

	// 2. The tier: Max → Basic keeping the end, Basic → Max converting the
	// time left (60 Basic days are under 20 Max days), and back.
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "tier": "basic", "reason": "pass mal attribué"})
	if code != http.StatusOK || str(body, "tier") != "basic" || !at(body, "expiresAt").Equal(later) || str(body, "previousTier") != "max" {
		t.Fatalf("Max → Basic = %d %v", code, body)
	}
	pushed("Pass modifié", "Basic")
	if tier, _ := tokenTier(box1); tier != "basic" {
		t.Fatalf("token after Max → Basic = %s", tier)
	}
	rate := licensingdomain.DefaultCatalogue().Rate()
	before := time.Now()
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "tier": "max", "convert": true, "reason": "achat Max à la main"})
	want := before.Add(licensingdomain.ConvertBasicToMax(later.Sub(before), rate))
	converted := at(body, "expiresAt")
	if code != http.StatusOK || str(body, "tier") != "max" || converted.Sub(want).Abs() > time.Hour+time.Second || body["convert"] != true {
		t.Fatalf("Basic → Max converted = %d %v, want about %v", code, body, want)
	}
	before = time.Now()
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "tier": "basic", "convert": true, "reason": "retour au Basic"})
	want = before.Add(licensingdomain.ConvertMaxToBasic(converted.Sub(before), rate))
	if code != http.StatusOK || str(body, "tier") != "basic" || at(body, "expiresAt").Sub(want).Abs() > time.Hour+time.Second {
		t.Fatalf("Max → Basic converted = %d %v, want about %v", code, body, want)
	}
	if !at(body, "expiresAt").After(converted) {
		t.Fatalf("Max → Basic converted ends %v, before the Max end %v", body["expiresAt"], converted)
	}
	if code, _ = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "tier": "basic", "reason": "même niveau"}); code != http.StatusBadRequest {
		t.Fatalf("same tier = %d, want 400", code)
	}

	// 3. Stop: Free at once, and the next token says so.
	code, body = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "stop": true, "reason": "remboursé"})
	if code != http.StatusOK || body["active"] != false || str(body, "tier") != "free" || str(body, "previousTier") != "basic" {
		t.Fatalf("stop = %d %v", code, body)
	}
	pushed("Pass arrêté", box1)
	if tier, ok := tokenTier(box1); tier != "free" || ok {
		t.Fatalf("token after the stop = %s %v, want Free and no token", tier, ok)
	}
	if code, _ = ops.call(http.MethodPost, adjust, map[string]any{"boxId": box1, "stop": true, "reason": "encore"}); code != http.StatusBadRequest {
		t.Fatalf("stop an ended pass = %d, want 400", code)
	}

	// A lifetime pass keeps its own gesture.
	if code, body = ops.call(http.MethodPost, base+"lifetime", map[string]any{"boxId": box2, "tier": "max", "reason": "testeur"}); code != http.StatusOK {
		t.Fatalf("lifetime = %d %v", code, body)
	}
	for _, req := range []map[string]any{
		{"boxId": box2, "stop": true, "reason": "fin"},
		{"boxId": box2, "tier": "basic", "reason": "niveau"},
		{"boxId": box2, "expiresAt": soon.Format(time.RFC3339), "reason": "date"},
	} {
		if code, body := ops.call(http.MethodPost, adjust, req); code != http.StatusConflict {
			t.Fatalf("adjust a lifetime pass %v = %d %v, want 409", req, code, body)
		}
	}

	// 4. No payment, no renewal: the revenue and the figures stay.
	if n := payments(); n != paid {
		t.Fatalf("%d payments after the corrections, want %d", n, paid)
	}
	if n := ledger(); n != renewals {
		t.Fatalf("%d renewals recorded after the corrections, want %d", n, renewals)
	}
	for _, m := range months {
		if n := renewed(m); n != figures[m] {
			t.Fatalf("renewed in %s = %v after the corrections, want %v", m, n, figures[m])
		}
	}

	// 5. The action log: who, when, before, after, why.
	for kind, reason := range map[string]string{
		"end":  "erreur de saisie",
		"tier": "pass mal attribué",
		"stop": "remboursé",
	} {
		waitForRow(t, 10*time.Second,
			`SELECT count(*) FROM audit_logs WHERE action = 'PASS_ADJUSTED_BY_ADMIN' AND tenant_id = $1 AND target_id = $2
			   AND metadata->>'reason' = $3 AND metadata->>'kind' = $4 AND metadata->>'from' <> '' AND metadata->>'to' <> ''
			   AND metadata->>'box' = $5 AND actor_id = (SELECT id FROM users WHERE email = $6)`,
			w.owner.tenantID, accountID, reason, kind, box1, email)
	}
	// Six corrections went through; the refused ones left no trace.
	waitForRow(t, 10*time.Second, `SELECT count(*) - 5 FROM audit_logs WHERE action = 'PASS_ADJUSTED_BY_ADMIN' AND tenant_id = $1`, w.owner.tenantID)
	if n := countRows(t, `SELECT count(*) FROM audit_logs WHERE action = 'PASS_ADJUSTED_BY_ADMIN' AND tenant_id = $1`, w.owner.tenantID); n != 6 {
		t.Fatalf("%d corrections in the log, want 6", n)
	}
	code, body = ops.call(http.MethodGet, "/api/v1/admin/households/"+w.owner.tenantID+"/history", nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body["events"]), "arrêté") {
		t.Fatalf("history = %d %v", code, body)
	}
	code, body = ops.call(http.MethodGet, "/api/v1/admin/audit?kind=PASS_ADJUSTED_BY_ADMIN&admin="+email, nil)
	if code != http.StatusOK || !strings.Contains(fmt.Sprint(body), "remboursé") {
		t.Fatalf("audit = %d %v", code, body)
	}
}
