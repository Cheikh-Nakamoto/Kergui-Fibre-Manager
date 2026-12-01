package mobilecore

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// The reserved Wi-Fi network by network in the phone's core (#160): the
// lists in the close and its preview, kept in the state, « Autoriser » on
// the networks the household names, and a call that may rewrite the lists
// not cut at 30 s.

type listsPreview struct {
	Lists      map[string][]string `json:"lists"`
	PerNetwork bool                `json:"per_network"`
	Candidates []string            `json:"candidates"`
	Suggested  map[string][]string `json:"suggested"`
	Slots      int                 `json:"slots"`
	SlotsKnown bool                `json:"slots_known"`
	Rules      int                 `json:"rules"`
}

func TestWiFiLock_ListsPerNetworkThroughTheCore(t *testing.T) {
	c, _, box := lockCore(t)
	allow := `{"allow":{"` + lockAP1 + `":["` + lockLaptop + `"],"` + lockAP5 + `":[]}}`

	status, body := call(t, c, "POST", "/api/wifi/lock/close", `{"preview":true,`+allow[1:])
	if status != http.StatusOK {
		t.Fatalf("preview = %d %s", status, body)
	}
	var p listsPreview
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	if !p.PerNetwork || p.Rules != 3 || !p.SlotsKnown || p.Slots != 64 {
		t.Fatalf("preview = %+v, want per network, 3 rules of 64", p)
	}
	if !slices.Equal(p.Lists[lockAP1], []string{lockPhone, lockLaptop}) || !slices.Equal(p.Lists[lockAP5], []string{lockPhone}) {
		t.Fatalf("lists = %v", p.Lists)
	}
	// The laptop was seen on the 5 GHz network (its station there): checked
	// there by default, not on the 2.4 GHz one.
	if !slices.Contains(p.Suggested[lockAP5], lockLaptop) || slices.Contains(p.Suggested[lockAP1], lockLaptop) {
		t.Errorf("suggested = %v, want the laptop on AP5 only", p.Suggested)
	}

	if status, body := call(t, c, "POST", "/api/wifi/lock/close", allow); status != http.StatusOK {
		t.Fatalf("close = %d %s", status, body)
	}
	if !box.Admits(lockAP1, lockLaptop) || box.Admits(lockAP5, lockLaptop) {
		t.Fatalf("laptop admitted on AP1 %v, AP5 %v; want AP1 only", box.Admits(lockAP1, lockLaptop), box.Admits(lockAP5, lockLaptop))
	}
	var st struct {
		Lists map[string][]string `json:"lists"`
	}
	_, body = call(t, c, "GET", "/api/wifi/lock", "")
	if err := json.Unmarshal([]byte(body), &st); err != nil || !slices.Equal(st.Lists[lockAP5], []string{lockPhone}) {
		t.Fatalf("state lists = %v (%v)", st.Lists, err)
	}

	// « Autoriser » a newcomer on the 5 GHz network only: one rule.
	box.Join(mockrouter.Station{MAC: lockStranger, Hostname: "Tablette", IP: "192.168.1.31", AP: lockAP5})
	writes := box.WiFiWrites()
	if status, body := call(t, c, "PUT", "/api/approvals/"+lockStranger, `{"aps":["`+lockAP5+`"]}`); status != http.StatusOK {
		t.Fatalf("authorise = %d %s", status, body)
	}
	if n := box.WiFiWrites() - writes; n != 1 {
		t.Errorf("authorising on one network wrote %d times, want once", n)
	}
	if !box.Admits(lockAP5, lockStranger) || box.Admits(lockAP1, lockStranger) {
		t.Errorf("newcomer admitted on AP5 %v, AP1 %v; want AP5 only", box.Admits(lockAP5, lockStranger), box.Admits(lockAP1, lockStranger))
	}
	noHazard(t, box)
}

// A call that may rewrite the reserved Wi-Fi's lists is not cut at the 30 s
// every other call has (#160); a read still is.
func TestTimeoutFor(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         time.Duration
	}{
		{"GET", "/api/wifi/lock", requestTimeout},
		{"GET", "/api/devices", requestTimeout},
		{"POST", "/api/wifi/lock/close", lockWriteTimeout},
		{"POST", "/api/wifi/lock/window", lockWriteTimeout},
		{"PUT", "/api/approvals/02:aa:cc:00:01:03", lockWriteTimeout},
		{"DELETE", "/api/approvals/02:aa:cc:00:01:03", lockWriteTimeout},
		{"POST", "/api/devices/02:aa:cc:00:01:03/block", lockWriteTimeout},
		{"PATCH", "/api/devices/02:aa:cc:00:01:03", requestTimeout},
		{"PUT", "/api/approvals", requestTimeout},
	} {
		if got := timeoutFor(tc.method, tc.path); got != tc.want {
			t.Errorf("%s %s: %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
	if lockWriteTimeout < 5*time.Minute {
		t.Errorf("lockWriteTimeout = %v: 80 rules at 1.5 s are two minutes", lockWriteTimeout)
	}
}

// One network ticked through the core (#167): the close carries networks,
// the 2.4 GHz network is never written, and the state says which one is
// reserved.
func TestWiFiLock_OneNetworkThroughTheCore(t *testing.T) {
	c, _, box := lockCore(t)
	touched := box.WiFiTouches(lockAP1)
	status, body := call(t, c, "POST", "/api/wifi/lock/close", `{"preview":true,"networks":["`+lockAP5+`"]}`)
	if status != http.StatusOK {
		t.Fatalf("preview = %d %s", status, body)
	}
	var p struct {
		ClosedAPs []string `json:"closed_aps"`
		Networks  []string `json:"networks"`
	}
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Networks, []string{lockAP5}) || !slices.Equal(p.ClosedAPs, []string{lockAP1, lockAP5}) {
		t.Fatalf("preview networks %v of %v", p.Networks, p.ClosedAPs)
	}
	if status, body := call(t, c, "POST", "/api/wifi/lock/close", `{"networks":["`+lockAP5+`"]}`); status != http.StatusOK {
		t.Fatalf("close = %d %s", status, body)
	}
	if box.WiFiPolicy(lockAP5) != "Allow" || box.WiFiPolicy(lockAP1) != "Disabled" || box.WiFiTouches(lockAP1) != touched {
		t.Fatalf("AP1 %s (%d writes), AP5 %s; want AP5 alone reserved", box.WiFiPolicy(lockAP1),
			box.WiFiTouches(lockAP1)-touched, box.WiFiPolicy(lockAP5))
	}
	var st struct {
		State    string   `json:"state"`
		Networks []string `json:"networks"`
	}
	_, body = call(t, c, "GET", "/api/wifi/lock", "")
	if err := json.Unmarshal([]byte(body), &st); err != nil || st.State != "closed" || !slices.Equal(st.Networks, []string{lockAP5}) {
		t.Fatalf("state = %+v (%v)", st, err)
	}
	if status, body := call(t, c, "POST", "/api/wifi/lock/open", ""); status != http.StatusOK {
		t.Fatalf("open = %d %s", status, body)
	}
	if box.WiFiTouches(lockAP1) != touched {
		t.Errorf("the reopening wrote AP1")
	}
	noHazard(t, box)
}
