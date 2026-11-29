package mobilecore

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// The reserved Wi-Fi and the household's relay (RFC-007 D9, #109), the
// owner's core's side: it signs the add window it opened in the relay
// policy, again for « Encore 5 min », and learns the relay's address from
// the relay's own signed device list, so a close always lets the relay in.

const pinOfTheBox = "ab:12:cd:34"

func TestSignRelayPolicy_CarriesTheAddWindow(t *testing.T) {
	c, clk, _ := lockCore(t)
	bundle, _ := signBundle(t, c, "T1", nil, map[string]any{"routerPin": pinOfTheBox})

	first, ok := signPolicy(t, c, "T1", bundle, nil)
	if !ok {
		t.Fatal("nothing signed")
	}
	if p := openPolicy(t, c, "T1", first); p.WiFiWindow != nil {
		t.Fatalf("a window is signed while none runs: %+v", p.WiFiWindow)
	}

	closeWiFi(t, c)
	if status, body := call(t, c, "POST", "/api/wifi/lock/window", `{"action":"open"}`); status != http.StatusOK {
		t.Fatalf("open the window = %d %s", status, body)
	}
	second, ok := signPolicy(t, c, "T1", bundle, &first)
	if !ok {
		t.Fatal("the window did not move the policy")
	}
	p := openPolicy(t, c, "T1", second)
	w := p.WiFiWindow
	if w == nil || w.Box != pinOfTheBox || !w.Start.Equal(clk.now()) || !w.Until.Equal(clk.now().Add(5*time.Minute)) ||
		!slices.Equal(w.APs, []string{lockAP1, lockAP5}) {
		t.Fatalf("signed window = %+v", w)
	}
	if _, err := p.Window(pinOfTheBox, clk.now().Add(time.Minute)); err != nil {
		t.Fatalf("a relay refuses the window: %v", err)
	}
	if _, ok := signPolicy(t, c, "T1", bundle, &second); ok {
		t.Fatal("an unchanged window was signed again")
	}

	// « Encore 5 min » is signed again, with the new deadline.
	if status, body := call(t, c, "POST", "/api/wifi/lock/window", `{"action":"extend"}`); status != http.StatusOK {
		t.Fatalf("extend = %d %s", status, body)
	}
	third, ok := signPolicy(t, c, "T1", bundle, &second)
	if !ok || !openPolicy(t, c, "T1", third).WiFiWindow.Until.Equal(clk.now().Add(10*time.Minute)) {
		t.Fatal("« Encore 5 min » was not signed again")
	}

	// « Refermer maintenant »: the window leaves the policy.
	if status, body := call(t, c, "POST", "/api/wifi/lock/window", `{"action":"close"}`); status != http.StatusOK {
		t.Fatalf("close the window = %d %s", status, body)
	}
	fourth, ok := signPolicy(t, c, "T1", bundle, &third)
	if !ok || openPolicy(t, c, "T1", fourth).WiFiWindow != nil {
		t.Fatal("the window closed early is still signed")
	}
}

// #132: the owner's core signs its wish for the Wi-Fi — reserved or open,
// its networks, since when — so the relay keeps the same and tells a box
// opened outside Kergui. A wish never set is not signed; an unchanged one is
// not signed again.
func TestSignRelayPolicy_CarriesTheHouseholdsWish(t *testing.T) {
	c, clk, _ := lockCore(t)
	bundle, _ := signBundle(t, c, "T1", nil, map[string]any{"routerPin": pinOfTheBox})
	first, ok := signPolicy(t, c, "T1", bundle, nil)
	if !ok {
		t.Fatal("nothing signed")
	}
	if p := openPolicy(t, c, "T1", first); p.WiFiIntent != nil {
		t.Fatalf("a wish is signed while the household never set one: %+v", p.WiFiIntent)
	}

	closeWiFi(t, c)
	second, ok := signPolicy(t, c, "T1", bundle, &first)
	if !ok {
		t.Fatal("the reservation did not move the policy")
	}
	p := openPolicy(t, c, "T1", second)
	w, ok := p.Intent(pinOfTheBox)
	if !ok || !w.Reserved || !w.Since.Equal(clk.now()) || !slices.Equal(w.HouseholdAPs, []string{lockAP1, lockAP5}) {
		t.Fatalf("signed wish = %+v, %v", p.WiFiIntent, ok)
	}
	if _, ok := signPolicy(t, c, "T1", bundle, &second); ok {
		t.Fatal("an unchanged wish was signed again")
	}

	clk.set(clk.now().Add(time.Hour))
	if status, body := call(t, c, "POST", "/api/wifi/lock/open", ""); status != http.StatusOK {
		t.Fatalf("open = %d %s", status, body)
	}
	third, ok := signPolicy(t, c, "T1", bundle, &second)
	if !ok {
		t.Fatal("« Rouvrir » did not move the policy")
	}
	opened := openPolicy(t, c, "T1", third)
	if w, ok := opened.Intent(pinOfTheBox); !ok || w.Reserved || !w.Since.Equal(clk.now()) {
		t.Fatalf("signed wish after « Rouvrir » = %+v, %v", w, ok)
	}
}

// The relay marks itself in the device list it signs; the owner's core,
// once it checked the signature, keeps that address among the household's
// relays for the box, so « Réserver à la maison » lets the relay in.
func TestOpenDeviceSnapshot_LearnsTheRelaysAddress(t *testing.T) {
	c, _, _ := lockCore(t)
	relay := newRelay(t)
	bundle := bundleWith(t, c, credTenant, relay)
	const relayMAC = "02:00:00:00:00:9a"
	list := `[{"MAC":"ac:bb:cc:00:00:22","Relay":false},{"MAC":"` + strings.ToUpper(relayMAC) + `","Relay":true}]`
	at := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	if _, err := c.OpenDeviceSnapshot(credTenant, bundle, signedSnapshot(t, relay, credTenant, "devices", agentName(0), list, at)); err != nil {
		t.Fatal(err)
	}
	status, body := call(t, c, "GET", "/api/relay-devices", "")
	var got struct {
		MACs []string `json:"macs"`
	}
	if status != http.StatusOK || json.Unmarshal([]byte(body), &got) != nil || !slices.Equal(got.MACs, []string{relayMAC}) {
		t.Fatalf("GET /api/relay-devices = %d %s, want the relay alone", status, body)
	}

	// A list the relay did not sign teaches nothing.
	rogue := newRelay(t)
	other := `[{"MAC":"02:00:00:00:00:9b","Relay":true}]`
	if _, err := c.OpenDeviceSnapshot(credTenant, bundle, signedSnapshot(t, rogue, credTenant, "devices", agentName(0), other, at)); err == nil {
		t.Fatal("a rogue list was opened")
	}
	if _, body := call(t, c, "GET", "/api/relay-devices", ""); strings.Contains(body, "9b") {
		t.Fatalf("a rogue relay's address was kept: %s", body)
	}
}
