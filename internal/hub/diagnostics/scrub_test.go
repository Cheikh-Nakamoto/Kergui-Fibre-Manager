package diagnostics

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScrub_TruncatesAMACToItsMaker(t *testing.T) {
	for in, want := range map[string]string{
		"box aa:bb:cc:dd:ee:ff hors ligne":      "box AA:BB:CC:xx:xx:xx hors ligne",
		"télé AC-BB-CC-00-00-22.":               "télé AC-BB-CC-xx-xx-xx.",
		"[F0:9F:C2:12:34:56,ac:bb:cc:00:00:2a]": "[F0:9F:C2:xx:xx:xx,AC:BB:CC:xx:xx:xx]",
		// Already truncated (the app scrubs too): unchanged.
		"AA:BB:CC:xx:xx:xx": "AA:BB:CC:xx:xx:xx",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrub_MasksAPhoneNumber(t *testing.T) {
	for in, want := range map[string]string{
		"compte +221771234567 bloqué":     "compte +221••••67 bloqué",
		"compte +221 77 123 45 67 bloqué": "compte +221••••67 bloqué",
		"appelle le 77 123 45 67":         "appelle le +221••••67",
		"tel=771234567&x=1":               "tel=+221••••67&x=1",
		"fixe 33 820 00 11":               "fixe +221••••11",
		"221781234567":                    "+221••••67",
		"+33 6 12 34 56 78":               "+336••••78",
		// Already masked: unchanged.
		"+221••••67": "+221••••67",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrub_MasksASecretValue(t *testing.T) {
	for in, want := range map[string]string{
		"login user=admin password=Hunter2! ok":      "login user=admin password=*** ok",
		"pwd=abc&next=1":                             "pwd=***&next=1",
		"pass = 'deux mots'":                         "pass = ***",
		"access_token=eyJhbGciOi.x.y;":               "access_token=***;",
		"newPassword=Abcdef12":                       "newPassword=***",
		"SECRET=s3cr3t":                              "SECRET=***",
		`{"username":"admin","password":"Hunter2!"}`: `{"username":"admin","password":"***"}`,
		`{"Password" : "a \"quoted\" one", "n": 1}`:  `{"Password" : "***", "n": 1}`,
		`body={\"pwd\":\"Hunter2!\"}`:                `body={\"pwd\":\"***\"}`,
		"Authorization: Bearer kgs_abcDEF123":        "Authorization: Bearer ***",
		// Already masked: unchanged.
		"password=***": "password=***",
	} {
		if got := scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrub_LeavesATextWithoutSecretAlone(t *testing.T) {
	for _, in := range []string{
		"La box ne répond pas (délai dépassé après 10 s) sur https://192.168.1.1, build 38",
		"2026-12-03T10:00:00Z GET /api/devices 503 en 1250 ms",
		"version 0.3.7 (38), Android 14, OPPO CPH2307, fr-SN",
		"session 7f9c2a1e-4b6d-4c1a-9e2f-426614174000 refusée : 401",
		"Votre pass Max expire le 03/12/2026 ; passes vendus : 12",
		"",
	} {
		if got := scrub(in); got != in {
			t.Errorf("scrub(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestScrubContext_ScrubsEveryTextValue(t *testing.T) {
	raw := json.RawMessage(`{
		"box": {"mac": "aa:bb:cc:dd:ee:ff", "url": "https://192.168.1.1"},
		"password": "Hunter2!",
		"Token": 12345,
		"owners": ["+221771234567", "pwd=abc"],
		"aa:bb:cc:dd:ee:ff": "clé",
		"attempts": 3, "tls": true, "pin": null,
		"passes": "max"
	}`)
	got, err := scrubContext(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatalf("not JSON: %s", got)
	}
	box := m["box"].(map[string]any)
	if box["mac"] != "AA:BB:CC:xx:xx:xx" || box["url"] != "https://192.168.1.1" {
		t.Errorf("box = %v", box)
	}
	if m["password"] != "***" || m["Token"] != "***" {
		t.Errorf("secrets = %v, %v", m["password"], m["Token"])
	}
	if o := m["owners"].([]any); o[0] != "+221••••67" || o[1] != "pwd=***" {
		t.Errorf("owners = %v", o)
	}
	if m["AA:BB:CC:xx:xx:xx"] != "clé" {
		t.Errorf("a MAC as a key is not truncated: %s", got)
	}
	if m["attempts"] != float64(3) || m["tls"] != true || m["pin"] != nil || m["passes"] != "max" {
		t.Errorf("other values changed: %s", got)
	}
	if strings.Contains(string(got), "Hunter2") || strings.Contains(string(got), "dd:ee:ff") {
		t.Errorf("a secret is left: %s", got)
	}
}
