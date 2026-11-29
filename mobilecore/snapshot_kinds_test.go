package mobilecore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// Issue #151: the Wi-Fi, Conso and reserved-Wi-Fi screens open on the
// snapshot the relay signed, which the core checks as it does the device
// list: a relay of the bundle signed it, for this household, of this kind.
func TestOpenSnapshot_VerifiesEachScreensSnapshot(t *testing.T) {
	c := newCore(t, nil)
	relay := newRelay(t)
	bundle := bundleWith(t, c, credTenant, relay)
	at := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)

	for kind, body := range map[string]string{
		"ssids":        `{"ssids":[{"ID":"DEV.WIFI.AP1","Name":"MonWiFi-2G","Enabled":true}]}`,
		"wifi_lock":    `{"state":"closed","aps":[]}`,
		"wifi_blocked": `["ac:bb:cc:00:00:22"]`,
		"usage":        `[{"mac":"ac:bb:cc:00:00:22","period":"2026-11","bytes":42,"days":[{"day":"2026-11-29","bytes":42}]}]`,
	} {
		raw, err := c.OpenSnapshot(credTenant, bundle, kind, signedSnapshot(t, relay, credTenant, kind, agentName(0), body, at))
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		var got struct {
			AgentID string          `json:"agentId"`
			Kind    string          `json:"kind"`
			AsOf    time.Time       `json:"asOf"`
			Body    json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatal(err)
		}
		if got.AgentID != agentName(0) || got.Kind != kind || !got.AsOf.Equal(at) || string(got.Body) != body {
			t.Errorf("%s: opened %s", kind, raw)
		}
	}

	// What the box cannot serve comes as an empty body: null.
	raw, err := c.OpenSnapshot(credTenant, bundle, "wifi_lock", signedSnapshot(t, relay, credTenant, "wifi_lock", agentName(0), "", at))
	if err != nil || !strings.Contains(raw, `"body":null`) {
		t.Fatalf("an empty wifi_lock snapshot: %s, %v", raw, err)
	}

	body := `["ac:bb:cc:00:00:22"]`
	rogue := newRelay(t)
	for name, snap := range map[string]string{
		"unknown key":          signedSnapshot(t, rogue, credTenant, "wifi_blocked", agentName(0), body, at),
		"other household":      signedSnapshot(t, relay, "99999999-2222-3333-4444-555555555555", "wifi_blocked", agentName(0), body, at),
		"another kind":         signedSnapshot(t, relay, credTenant, "usage", agentName(0), body, at),
		"another relay's name": signedSnapshot(t, relay, credTenant, "wifi_blocked", "agent-z", body, at),
	} {
		if _, err := c.OpenSnapshot(credTenant, bundle, "wifi_blocked", snap); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := c.OpenSnapshot(credTenant, bundle, "", signedSnapshot(t, relay, credTenant, "usage", agentName(0), body, at)); err == nil {
		t.Error("a snapshot opened without saying which kind")
	}

	// The hub swapped the deny list under the relay's signature.
	var s map[string]any
	_ = json.Unmarshal([]byte(signedSnapshot(t, relay, credTenant, "wifi_blocked", agentName(0), body, at)), &s)
	payload, _ := base64.StdEncoding.DecodeString(s["payload"].(string))
	s["payload"] = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(payload), "00:22", "00:23", 1)))
	tampered, _ := json.Marshal(s)
	if _, err := c.OpenSnapshot(credTenant, bundle, "wifi_blocked", string(tampered)); !errors.Is(err, trust.ErrBadSignature) {
		t.Errorf("tampered deny list: err = %v, want a bad signature", err)
	}

	// A phone that is neither the owner's nor delegated vouches for nothing.
	if _, err := newCore(t, nil).OpenSnapshot(credTenant, bundle, "usage", signedSnapshot(t, relay, credTenant, "usage", agentName(0), "[]", at)); err == nil {
		t.Error("another phone opened the owner's snapshot")
	}
}
