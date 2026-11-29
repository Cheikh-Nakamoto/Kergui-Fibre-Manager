package mobilecore

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// Issue #152: the reads of one refresh go to the relay as one lot (GET
// /api/batch). The core signs a lot only of reads it would sign alone, and
// believes each answer only once the relay's signature over the whole
// result checks: VerifyCommandResult then hands them over read by read.

func lotBody(t *testing.T, paths ...string) string {
	t.Helper()
	b, err := trust.BatchBody(paths)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSignRemoteRequest_ALotOfReads(t *testing.T) {
	c := newCore(t, nil)
	bundle := bundleWith(t, c, credTenant, newRelay(t))
	reads := lotBody(t, "/api/wifi/ssids", "/api/wifi/blocked", "/api/usage", "/api/devices")
	s := signRequest(t, c, bundle, "GET", trust.PathBatch, reads, "")
	if s.Method != "GET" || s.Path != trust.PathBatch || string(s.Body) != reads {
		t.Fatalf("signed %s %s %s, want GET %s with the lot's body", s.Method, s.Path, s.Body, trust.PathBatch)
	}

	for name, r := range map[string]struct{ method, body string }{
		"signed as a write": {"POST", reads},
		"a write inside":    {"GET", `{"reads":[{"method":"POST","path":"/api/internet/cut"}]}`},
		"a read not remote": {"GET", `{"reads":[{"method":"GET","path":"/api/usage"},{"method":"GET","path":"/api/usage/devices/ac:bb:cc:00:00:22"}]}`},
		"another month":     {"GET", `{"reads":[{"method":"GET","path":"/api/usage?period=2026-01"}]}`},
		"a lot in a lot":    {"GET", `{"reads":[{"method":"GET","path":"/api/batch"}]}`},
		"no body":           {"GET", ""},
	} {
		if _, err := c.SignRemoteRequest(credTenant, bundle, r.method, trust.PathBatch, r.body, ""); err == nil {
			t.Errorf("%s: signed", name)
		}
	}
}

func TestSignRemoteRequest_AViewMemberSendsALot(t *testing.T) {
	owner := newCore(t, nil)
	member := newCore(t, nil)
	keys := memberKeysOf(t, member)
	ch, _ := json.Marshal(map[string]any{"delegate": map[string]any{"ed25519": keys.Ed25519, "x25519": keys.X25519, "scope": "view", "label": "Awa"}})
	bundle, err := owner.SignTrustBundle(credTenant, bundleWith(t, owner, credTenant, newRelay(t)), string(ch))
	if err != nil {
		t.Fatal(err)
	}
	signRequest(t, member, bundle, "GET", trust.PathBatch, lotBody(t, "/api/usage", "/api/wifi/ssids"), "")
}

// verifiedLot is VerifyCommandResult's answer to a lot.
type verifiedLot struct {
	AgentID string `json:"agentId"`
	Status  int    `json:"status"`
	Reads   []struct {
		Path       string          `json:"path"`
		Status     int             `json:"status"`
		Body       json.RawMessage `json:"body"`
		ServedFrom string          `json:"servedFrom"`
		AsOf       time.Time       `json:"asOf"`
	} `json:"reads"`
}

func TestVerifyCommandResult_ALotReadByRead(t *testing.T) {
	c := newCore(t, nil)
	relay := newRelay(t)
	bundle := bundleWith(t, c, credTenant, relay)
	s := signRequest(t, c, bundle, "GET", trust.PathBatch, lotBody(t, "/api/wifi/ssids", "/api/usage"), "")
	asOf := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	signed, err := trust.NewBatchResult(relay, credTenant, s.CmdID, 1, []trust.ReadResult{
		{Path: "/api/wifi/ssids", Status: http.StatusOK, Body: json.RawMessage(`[{"ID":"DEV.WIFI.AP1"}]`)},
		{Path: "/api/usage", Status: http.StatusOK, Body: json.RawMessage(`[]`), ServedFrom: trust.ServedFromSnapshot, AsOf: asOf},
	}, asOf.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(signed)
	out, err := c.VerifyCommandResult(credTenant, s.CmdID, bundle, string(raw))
	if err != nil {
		t.Fatalf("VerifyCommandResult: %v", err)
	}
	var got verifiedLot
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != http.StatusOK || got.AgentID != agentName(0) || len(got.Reads) != 2 {
		t.Fatalf("lot = %s", out)
	}
	if r := got.Reads[0]; r.Path != "/api/wifi/ssids" || r.Status != http.StatusOK || string(r.Body) != `[{"ID":"DEV.WIFI.AP1"}]` || r.ServedFrom != "" || !r.AsOf.IsZero() {
		t.Fatalf("ssids = %+v", r)
	}
	if r := got.Reads[1]; r.ServedFrom != "snapshot" || !r.AsOf.Equal(asOf) {
		t.Fatalf("usage = %+v, want served from the relay's last read as of %s", r, asOf)
	}

	// One answer changed by the hub: nothing of the lot is believed.
	var res trust.Result
	_ = json.Unmarshal(signed.Payload, &res)
	res.Reads[0].Body = json.RawMessage(`[]`)
	payload, _ := json.Marshal(res)
	forged, _ := json.Marshal(trust.SignedResult{Payload: payload, Sig: signed.Sig})
	if _, err := c.VerifyCommandResult(credTenant, s.CmdID, bundle, string(forged)); !errors.Is(err, trust.ErrBadSignature) {
		t.Fatalf("a lot with one answer changed: err = %v, want ErrBadSignature", err)
	}
}

// TestRemote_ALotOnTheMockRelay: the owner's core signs a lot of the four
// remote reads, a relay core on the F6600P mock runs it on its session, and
// the owner's core believes each answer.
func TestRemote_ALotOnTheMockRelay(t *testing.T) {
	w := newMockRelayWorld(t)
	w.do("GET", "/api/devices", "") // the relay is up and logged in
	logins := w.box.Logins()

	reads := []string{"/api/wifi/ssids", "/api/wifi/blocked", "/api/usage", "/api/devices"}
	out := w.doRaw("GET", trust.PathBatch, lotBody(t, reads...))
	var got verifiedLot
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status != http.StatusOK || len(got.Reads) != len(reads) {
		t.Fatalf("lot = %s", out)
	}
	for i, r := range got.Reads {
		if r.Path != reads[i] || r.Status != http.StatusOK || len(r.Body) == 0 {
			t.Fatalf("read %d = %s %d %s, want %s 200", i, r.Path, r.Status, r.Body, reads[i])
		}
	}
	if !strings.Contains(string(got.Reads[3].Body), relayPhoneMAC) {
		t.Fatalf("devices = %s, want the box's list", got.Reads[3].Body)
	}
	if n := w.box.Logins() - logins; n > 0 {
		t.Fatalf("the lot logged in to the box %d times, want it on the relay's session", n)
	}
}
