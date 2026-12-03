package e2e

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestE2E_Diagnostics is issue #174 (parent #173): the app's error reports.
// The app reports a blocking failure without an account (the « Connecter ma
// box » screen comes before any sign-in): the hub accepts it (202, its id
// and its group), scrubbed of the box's MAC, the numbers and the passwords.
// Two reports of one stage and code from two phones make one group of two
// phones. A report carrying a valid licensing session keeps its account; a
// refused session is no error. An installation's 21st report of the day is
// refused, and taken again a day later. A malformed report is refused, and
// the route has its own budget per address. The back-office routes are for
// platform administrators: they list the groups with their counts, show a
// group's last reports with their journal, and set its status; a group
// fixed in build 40 stays fixed on a report from build 39 and comes back on
// one from build 41, both in the action log. On the hub's clock, a report
// older than 90 days is erased and its group keeps its count.
func TestE2E_Diagnostics(t *testing.T) {
	run := randomDigits(t, 8)
	ownerNumber := "+22177" + randomDigits(t, 7)
	clk := &fakeClock{now: time.Now().UTC().Truncate(time.Second)}
	w := newWorldWith(t, fastTimings, withPhoneOwner(ownerNumber), withClock(clk))
	ctx := context.Background()
	// The app's calls, each from its own address: the route's per-address
	// budget is checked on its own below.
	app := &releaseClient{t: t, hub: w.hub.URL}
	const reports = "/diagnostics/v1/reports"
	// The groups are global to the hub and the database is shared: every
	// run reports its own codes.
	codeGroup, codeRate, codePurge := "E2E_GROUP_"+run, "E2E_RATE_"+run, "E2E_PURGE_"+run
	report := func(install, code string, build int) map[string]any {
		return map[string]any{
			"installationId": install,
			"occurredAt":     clk.Now().Add(-time.Minute).Format(time.RFC3339),
			"stage":          "reach",
			"code":           code,
			"message":        "La box aa:bb:cc:dd:ee:ff ne répond pas.",
			"app":            map[string]any{"version": "0.3.7", "build": build, "channel": "play"},
			"device": map[string]any{"platform": "android", "os": "14", "manufacturer": "OPPO",
				"model": "CPH2307", "locale": "fr-SN"},
			"context": map[string]any{"url": "https://192.168.1.1", "password": "Hunter2!", "owner": "+221771234567"},
			"journal": "10:15 login password=Hunter2! as admin\n10:15 owner 77 123 45 67\n10:16 refused " + run,
		}
	}
	send := func(session string, body map[string]any) (int, map[string]any) {
		t.Helper()
		return app.call(http.MethodPost, reports, session, body)
	}
	accepted := func(session string, body map[string]any) (id, group string) {
		t.Helper()
		code, out := send(session, body)
		if code != http.StatusAccepted || str(out, "id") == "" || str(out, "group") == "" {
			t.Fatalf("report = %d %v, want 202 {id, group}", code, out)
		}
		return str(out, "id"), str(out, "group")
	}
	installA, installB, installC := "e2e-a-"+run, "e2e-b-"+run, "e2e-c-"+run

	// 1. An anonymous report is accepted, stored scrubbed and without an
	// account.
	idA, group := accepted("", report(installA, codeGroup, 38))
	var message, journal, contextJSON string
	var account *string
	if err := e2ePool(t).QueryRow(ctx, `SELECT message, journal, context::text, account_id::text
		FROM hub_error_reports WHERE id = $1`, idA).Scan(&message, &journal, &contextJSON, &account); err != nil {
		t.Fatal(err)
	}
	if account != nil {
		t.Fatalf("an anonymous report has the account %s", *account)
	}
	stored := message + "\n" + journal + "\n" + contextJSON
	for _, leak := range []string{"Hunter2", "dd:ee:ff", "771234567", "123 45 67"} {
		if strings.Contains(stored, leak) {
			t.Fatalf("the stored report carries %q:\n%s", leak, stored)
		}
	}
	for _, kept := range []string{"AA:BB:CC:xx:xx:xx", "password=***", "+221••••67", "refused " + run, `"password": "***"`} {
		if !strings.Contains(stored, kept) {
			t.Fatalf("the stored report lacks %q:\n%s", kept, stored)
		}
	}

	// 2. The same stage and code from another phone: the same group.
	if _, g := accepted("", report(installB, codeGroup, 38)); g != group {
		t.Fatalf("the second report is in group %s, want %s", g, group)
	}

	// 3. A malformed report is refused.
	for name, change := range map[string]func(map[string]any){
		"no installation id": func(b map[string]any) { delete(b, "installationId") },
		"an unknown stage":   func(b map[string]any) { b["stage"] = "wifi" },
		"a lower-case code":  func(b map[string]any) { b["code"] = "reach_failed" },
		"a message too long": func(b map[string]any) { b["message"] = strings.Repeat("x", 301) },
		"a build in text": func(b map[string]any) {
			b["app"] = map[string]any{"version": "0.3.7", "build": "38", "channel": "play"}
		},
		"a context list":     func(b map[string]any) { b["context"] = []string{"a"} },
		"a body over 96 KiB": func(b map[string]any) { b["journal"] = strings.Repeat("j", 97<<10) },
	} {
		body := report(installC, codeGroup, 38)
		change(body)
		if code, out := send("", body); code != http.StatusBadRequest || releaseErrCode(out) != "REPORT_INVALID" {
			t.Fatalf("%s = %d %v, want 400 REPORT_INVALID", name, code, out)
		}
	}

	// 4. A valid licensing session keeps the account; a refused one is no
	// error, the report is kept without it.
	var accountID string
	if err := e2ePool(t).QueryRow(ctx, `SELECT id::text FROM hub_licensing_accounts WHERE phone = $1`, ownerNumber).Scan(&accountID); err != nil {
		t.Fatal(err)
	}
	idSigned, _ := accepted(w.owner.session, report(installA, codeGroup, 38))
	idForged, _ := accepted("kgs_forged-session-token", report(installA, codeGroup, 38))
	for id, want := range map[string]string{idSigned: accountID, idForged: ""} {
		var got *string
		if err := e2ePool(t).QueryRow(ctx, `SELECT account_id::text FROM hub_error_reports WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (want == "") || (got != nil && *got != want) {
			t.Fatalf("report %s has the account %v, want %q", id, got, want)
		}
	}

	// 5. Twenty reports a day per installation; the 21st is refused, and a
	// day later the installation reports again.
	for i := 0; i < 20; i++ {
		accepted("", report(installC, codeRate, 38))
	}
	if code, out := send("", report(installC, codeRate, 38)); code != http.StatusTooManyRequests || releaseErrCode(out) != "REPORT_RATE_LIMITED" {
		t.Fatalf("the 21st report = %d %v, want 429 REPORT_RATE_LIMITED", code, out)
	}
	clk.advance(24*time.Hour + time.Second)
	accepted("", report(installC, codeRate, 38))

	// 6. The route's own budget per address answers too.
	limited := false
	for i := 0; i < 40 && !limited; i++ {
		code, _ := callFrom(t, w.hub.URL, "203.0.113.174", http.MethodPost, reports, "", map[string]any{})
		limited = code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("40 reports in a row from one address were never limited")
	}

	// 7. Nobody but a platform administrator on the back-office routes.
	const adminBase = "/api/v1/admin/diagnostics/groups"
	routes := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, adminBase, nil},
		{http.MethodGet, adminBase + "/" + group, nil},
		{http.MethodPost, adminBase + "/" + group + "/status", map[string]any{"status": "fixing"}},
	}
	anon := &ownerApp{t: t, hub: w.hub}
	for _, r := range routes {
		if code, _ := anon.call(r.method, r.path, r.body); code != http.StatusUnauthorized {
			t.Fatalf("%s %s anonymously = %d, want 401", r.method, r.path, code)
		}
		if code, _ := w.owner.call(r.method, r.path, r.body); code != http.StatusForbidden {
			t.Fatalf("%s %s as a household owner = %d, want 403", r.method, r.path, code)
		}
	}
	ops := releasesAdmin(t, w, "diagnostics-"+run)

	// 8. The list: one group of four reports from two phones, all of the
	// last day; the detail: its reports, journal included.
	findGroup := func(query string) map[string]any {
		t.Helper()
		code, body := ops.call(http.MethodGet, adminBase+query, nil)
		if code != http.StatusOK {
			t.Fatalf("groups%s = %d %v", query, code, body)
		}
		list, _ := body["groups"].([]any)
		for _, g := range list {
			if m := g.(map[string]any); str(m, "id") == group {
				return m
			}
		}
		return nil
	}
	num := func(m map[string]any, k string) int { f, _ := m[k].(float64); return int(f) }
	g := findGroup("")
	if g == nil || str(g, "code") != codeGroup || str(g, "stage") != "reach" || str(g, "platform") != "android" ||
		str(g, "status") != "new" || str(g, "title") != "reach · "+codeGroup || num(g, "reports") != 4 ||
		num(g, "phones") != 2 || num(g, "minBuild") != 38 || num(g, "maxBuild") != 38 {
		t.Fatalf("the group in the list = %v", g)
	}
	// Its reports were made before the clock moved a day: none in 24 h.
	if num(g, "reports24h") != 0 {
		t.Fatalf("the group's reports of the last 24 h = %v, want 0", g["reports24h"])
	}
	if g := findGroup("?status=new"); g == nil {
		t.Fatal("the group is not in ?status=new")
	}
	if code, body := ops.call(http.MethodGet, adminBase+"?status=closed", nil); code != http.StatusBadRequest {
		t.Fatalf("a bad status filter = %d %v, want 400", code, body)
	}
	code, det := ops.call(http.MethodGet, adminBase+"/"+group, nil)
	if code != http.StatusOK {
		t.Fatalf("detail = %d %v", code, det)
	}
	list, _ := det["reports"].([]any)
	if dg, _ := det["group"].(map[string]any); dg == nil || str(dg, "id") != group || len(list) != 4 {
		t.Fatalf("detail = %v", det)
	}
	first := list[0].(map[string]any)
	if !strings.Contains(str(first, "journal"), "refused "+run) || str(first, "installationId") == "" ||
		first["app"] == nil || first["device"] == nil || first["context"] == nil {
		t.Fatalf("a report in the detail = %v", first)
	}
	for _, missing := range []string{"00000000-0000-4000-8000-000000000000", "not-a-uuid"} {
		if code, _ := ops.call(http.MethodGet, adminBase+"/"+missing, nil); code != http.StatusNotFound {
			t.Fatalf("detail of %s = %d, want 404", missing, code)
		}
	}

	// 9. « Corrigé » needs the build; fixed in 40, it stays fixed on a
	// report from 39 and is new again on one from 41.
	status := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		return ops.call(http.MethodPost, adminBase+"/"+group+"/status", body)
	}
	if code, body := status(map[string]any{"status": "fixed"}); code != http.StatusBadRequest {
		t.Fatalf("fixed without a build = %d %v, want 400", code, body)
	}
	if code, body := status(map[string]any{"status": "done"}); code != http.StatusBadRequest {
		t.Fatalf("an unknown status = %d %v, want 400", code, body)
	}
	code, set := status(map[string]any{"status": "fixed", "fixedInBuild": 40, "note": "Permission demandée au démarrage.",
		"title": "Réseau local refusé"})
	if code != http.StatusOK || str(set, "status") != "fixed" || num(set, "fixedInBuild") != 40 ||
		str(set, "title") != "Réseau local refusé" || str(set, "note") != "Permission demandée au démarrage." {
		t.Fatalf("set fixed = %d %v", code, set)
	}
	accepted("", report(installA, codeGroup, 39))
	if g := findGroup("?status=fixed"); g == nil || num(g, "minBuild") != 38 || num(g, "maxBuild") != 39 {
		t.Fatalf("after a report from build 39, the fixed group = %v", g)
	}
	accepted("", report(installB, codeGroup, 41))
	if g := findGroup("?status=new"); g == nil || num(g, "fixedInBuild") != 40 || num(g, "maxBuild") != 41 || num(g, "reports") != 6 {
		t.Fatalf("after a report from build 41, the group = %v, want new again", g)
	}
	// Both in the action log: the admin's change, and the regression,
	// which nobody made.
	deadline := time.Now().Add(10 * time.Second)
	for {
		set := countRows(t, `SELECT count(*) FROM audit_logs WHERE action = 'ERROR_GROUP_STATUS_SET'
			AND actor_id = $1 AND target_id::text = $2 AND metadata->>'status' = 'fixed'`, ops.userID, group)
		back := countRows(t, `SELECT count(*) FROM audit_logs WHERE action = 'ERROR_GROUP_REGRESSED'
			AND actor_id IS NULL AND target_id::text = $1 AND (metadata->>'build')::int = 41`, group)
		if set == 1 && back == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("action log: %d status set, %d regressions; want 1 and 1", set, back)
		}
		time.Sleep(100 * time.Millisecond)
	}

	// 10. Ninety days on the hub's clock: a report past them is erased,
	// its group keeps its count.
	oldID, purgeGroup := accepted("", report(installA, codePurge, 38))
	clk.advance(90*24*time.Hour + time.Second)
	youngID, _ := accepted("", report(installB, codePurge, 38))
	if _, err := w.app.Diagnostics().Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, `SELECT count(*) FROM hub_error_reports WHERE id = $1`, oldID); n != 0 {
		t.Fatal("a report of more than 90 days is still stored")
	}
	if n := countRows(t, `SELECT count(*) FROM hub_error_reports WHERE id = $1`, youngID); n != 1 {
		t.Fatal("a report of the day was erased")
	}
	code, det = ops.call(http.MethodGet, adminBase+"/"+purgeGroup, nil)
	dg, _ := det["group"].(map[string]any)
	if list, _ := det["reports"].([]any); code != http.StatusOK || len(list) != 1 || num(dg, "reports") != 2 || num(dg, "phones") != 1 {
		t.Fatalf("after the purge, the group = %d %v", code, det)
	}
}
