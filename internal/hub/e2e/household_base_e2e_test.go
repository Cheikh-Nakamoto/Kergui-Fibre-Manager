package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/agent"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// Issue #141, end to end: the household's base — its approvals, its names,
// the owner's phones — is what the hub alerts from once the relay has the
// box. Seen on 2026-11-28 with a PC relay: away from home, devices approved
// at home came back « à vérifier », every arrival of a known device rang on
// WhatsApp, and the alerts never had the owner's names.

// sendLabels is the owner's app sending its names to the relay, in a command
// the owner signs (#95), as it does at home after a rename.
func (o *ownerApp) sendLabels(w *world, labels map[string]string, at time.Time) {
	o.t.Helper()
	type label struct {
		MAC  string    `json:"mac"`
		Name string    `json:"name"`
		At   time.Time `json:"at"`
	}
	var list []label
	for mac, name := range labels {
		list = append(list, label{MAC: mac, Name: name, At: at})
	}
	body, err := json.Marshal(map[string]any{"labels": list})
	if err != nil {
		o.t.Fatal(err)
	}
	signed, err := trust.NewCommand(o.keys, o.tenantID, http.MethodPost, agent.RouteLabels, body, time.Now(), 60*time.Second)
	if err != nil {
		o.t.Fatal(err)
	}
	code, out := o.call("POST", o.tenantPath("router/commands"), map[string]any{
		"payload": signed.Payload, "sig": signed.Sig, "body": body,
	})
	switch {
	case code == http.StatusAccepted:
		if waitForCommandDone(o.t, w, str(out, "commandId")) != http.StatusOK {
			o.t.Fatalf("the relay never ran the labels: %v", out)
		}
	case code != http.StatusOK:
		o.t.Fatalf("POST router/commands (labels) = %d %v", code, out)
	}
}

func TestE2E_AlertsComeFromTheHouseholdsBase(t *testing.T) {
	w := newWriteWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.household(t, ctx)
	if code, body := w.owner.call("PUT", w.owner.tenantPath("push-tokens"),
		map[string]any{"token": appPushToken, "platform": "android"}); code != http.StatusNoContent {
		t.Fatalf("PUT push-tokens = %d %v", code, body)
	}

	const (
		// Awa's tablet: approved and named on the owner's phone at home,
		// while the relay was paused for the owner. The hub never saw it.
		tablet = "aa:11:22:33:44:01"
		// Moussa's console: named, but its approval never reached the hub
		// (a member's rename: the hub lets only the owner or an admin
		// approve). It is the one alert of this test, under its name.
		console = "aa:11:22:33:44:02"
		// The owner's phone, under a new private address (a Wi-Fi profile
		// reset): declared by the owner's app (#87), never a stranger.
		ownerPhoneMAC = "fa:4b:47:00:00:41"
	)
	// What the owner's app does at home: the core's approvals go to the
	// hub (features/approvals.ts), the names to the relay, the owner's phone
	// to the inventory.
	if code, body := w.owner.call(http.MethodPut, w.owner.tenantPath("router/approvals"), map[string]any{"macs": []string{tablet}}); code != http.StatusOK {
		t.Fatalf("approvals = %d %v", code, body)
	}
	w.owner.sendLabels(w, map[string]string{tablet: "Tablette de Awa", console: "Console de Moussa"}, time.Now().UTC())
	if code, body := w.owner.call(http.MethodPut, w.owner.tenantPath("router/owner-devices"),
		map[string]any{"mac": ownerPhoneMAC, "ownerKey": w.owner.keys.KeyID()}); code != http.StatusOK {
		t.Fatalf("owner device = %d %v", code, body)
	}

	// The owner is away; the three join the Wi-Fi, under host names that
	// say nothing.
	stations := map[string]mockrouter.Station{
		tablet:        {MAC: tablet, Hostname: "android-7c1e2f", IP: "192.168.1.81", AP: "DEV.WIFI.AP1"},
		console:       {MAC: console, Hostname: "ESP_1A2B3C", IP: "192.168.1.82", AP: "DEV.WIFI.AP1"},
		ownerPhoneMAC: {MAC: ownerPhoneMAC, Hostname: "Pixel-8", IP: "192.168.1.83", AP: "DEV.WIFI.AP1"},
	}
	for _, s := range stations {
		w.box.Join(s)
	}

	alert := w.waitForAlert(t, ownerPhone, 30*time.Second)
	if !strings.Contains(alert.Text, "1. Console de Moussa, à ") {
		t.Fatalf("the alert does not use the owner's name: %q", alert.Text)
	}
	if !strings.HasPrefix(alert.Text, "Kergui : un appareil à vérifier") {
		t.Errorf("the alert is not about one device: %q", alert.Text)
	}
	for _, leak := range []string{"Tablette", "Pixel", "ESP_", console} {
		if strings.Contains(alert.Text, leak) {
			t.Errorf("the alert shows %q: %q", leak, alert.Text)
		}
	}
	events := currentEvents(t, w.owner.tenantID)
	if len(events) != 1 {
		t.Fatalf("got %d alerts, want only the console's", len(events))
	}
	devices, _ := events[0]["devices"].([]any)
	if len(devices) != 1 || str(devices[0].(map[string]any), "mac") != console ||
		str(devices[0].(map[string]any), "name") != "Console de Moussa" {
		t.Fatalf("the alert is about %v, want the console under its name", devices)
	}
	// The push says the same name.
	if push := w.waitForPush(t, appPushToken, 10*time.Second); !strings.Contains(push.Msg.Body, "Console de Moussa") {
		t.Errorf("the push does not use the owner's name: %q", push.Msg.Body)
	}

	// Every one of them leaves and comes back, as a household's devices do
	// all day: they are the household's now, nothing rings again.
	for mac, s := range stations {
		w.box.Leave(mac)
		waitForAssociated(t, w, mac, false)
		w.box.Join(s)
		waitForAssociated(t, w, mac, true)
	}
	time.Sleep(2 * w.timings.SnapshotEvery) // more than a window and a sweep
	if n := len(currentEvents(t, w.owner.tenantID)); n != 1 {
		t.Fatalf("got %d alerts after the returns, want still the one", n)
	}
	if n := countRows(t, `SELECT count(*) FROM hub_inventory_windows WHERE tenant_id = $1`, w.owner.tenantID); n != 1 {
		t.Fatalf("got %d alert windows, want 1", n)
	}
	// The inventory knows each by the household's name.
	if n := countRows(t, `SELECT count(*) FROM hub_inventory_macs WHERE tenant_id = $1 AND mac = $2 AND name = 'Tablette de Awa'`,
		w.owner.tenantID, tablet); n != 1 {
		t.Error("the inventory does not keep the tablet's name")
	}
}
