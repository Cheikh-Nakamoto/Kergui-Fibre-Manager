package trust

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A lot of reads (#152): one signed command for every read of a refresh, one
// signed result carrying each answer.

func TestParseBatch_ReadsOnly(t *testing.T) {
	body, err := BatchBody([]string{"/api/wifi/ssids", "/api/wifi/blocked", "/api/usage"})
	if err != nil {
		t.Fatal(err)
	}
	paths, err := ParseBatch(body)
	if err != nil {
		t.Fatalf("ParseBatch: %v", err)
	}
	if strings.Join(paths, " ") != "/api/wifi/ssids /api/wifi/blocked /api/usage" {
		t.Fatalf("paths = %v, want them in order", paths)
	}

	for name, raw := range map[string]string{
		"a write":          `{"reads":[{"method":"GET","path":"/api/usage"},{"method":"POST","path":"/api/devices/ac:bb:cc:00:00:22/block"}]}`,
		"no method":        `{"reads":[{"path":"/api/usage"}]}`,
		"a query":          `{"reads":[{"method":"GET","path":"/api/usage?period=2026-01"}]}`,
		"a climb":          `{"reads":[{"method":"GET","path":"/api/devices/../login"}]}`,
		"a nested lot":     `{"reads":[{"method":"GET","path":"/api/batch"}]}`,
		"twice the same":   `{"reads":[{"method":"GET","path":"/api/usage"},{"method":"GET","path":"/api/usage"}]}`,
		"empty":            `{"reads":[]}`,
		"an unknown field": `{"reads":[{"method":"GET","path":"/api/usage","body":"x"}]}`,
		"not JSON":         `reads`,
	} {
		if _, err := ParseBatch([]byte(raw)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}

	many := make([]string, MaxBatchReads+1)
	for i := range many {
		many[i] = "/api/r" + string(rune('a'+i))
	}
	if _, err := BatchBody(many); !errors.Is(err, ErrMalformed) {
		t.Errorf("%d reads: err = %v, want ErrMalformed", len(many), err)
	}
}

// TestBatchResult_SignatureCoversEachAnswer: every read's status, body and
// served_from travel inside the signed payload, so the hub cannot change one
// answer of a lot without breaking the signature.
func TestBatchResult_SignatureCoversEachAnswer(t *testing.T) {
	relay := mustID(t)
	asOf := now.Add(-40 * time.Second)
	reads := []ReadResult{
		{Path: "/api/wifi/ssids", Status: 200, Body: json.RawMessage(`[{"id":"AP1"}]`)},
		{Path: "/api/wifi/blocked", Status: 501, Body: json.RawMessage(`{"error":"not implemented"}`)},
		{Path: "/api/usage", Status: 200, Body: json.RawMessage(`[]`), ServedFrom: ServedFromSnapshot, AsOf: asOf},
	}
	sr, err := NewBatchResult(relay, tenant, "cmd-1", 1, reads, now)
	if err != nil {
		t.Fatal(err)
	}
	res, err := sr.Open(DomainResult, relay.Public().signPub())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if res.Status != 200 || len(res.Reads) != 3 {
		t.Fatalf("result = %+v, want 200 and three reads", res)
	}
	if r := res.Reads[2]; r.ServedFrom != ServedFromSnapshot || !r.AsOf.Equal(asOf) || string(r.Body) != `[]` {
		t.Fatalf("the usage read = %+v, want served from the last read as of %s", r, asOf)
	}
	if r := res.Reads[1]; r.Status != 501 || r.ServedFrom != "" || !r.AsOf.IsZero() {
		t.Fatalf("the deny list read = %+v", r)
	}

	// Each answer is covered: change any one and the signature breaks.
	for i, tamper := range []func(r *Result){
		func(r *Result) { r.Reads[0].Body = json.RawMessage(`[]`) },
		func(r *Result) { r.Reads[1].Status = 200 },
		func(r *Result) { r.Reads[2].ServedFrom = "" },
		func(r *Result) { r.Reads = r.Reads[:2] },
	} {
		changed := res
		changed.Reads = append([]ReadResult(nil), res.Reads...)
		tamper(&changed)
		payload, _ := json.Marshal(changed)
		forged := SignedResult{Payload: payload, Sig: sr.Sig}
		if _, err := forged.Open(DomainResult, relay.Public().signPub()); !errors.Is(err, ErrBadSignature) {
			t.Errorf("tamper %d: err = %v, want ErrBadSignature", i, err)
		}
	}
}

// TestResult_WithoutReadsKeepsItsShape: a single command's result carries no
// reads field, so a verifier that predates the lot still reads it.
func TestResult_WithoutReadsKeepsItsShape(t *testing.T) {
	sr, err := NewResult(mustID(t), tenant, "cmd-1", 1, 200, []byte(`[]`), now)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(sr.Payload), `"reads"`) {
		t.Fatalf("payload = %s, want no reads field", sr.Payload)
	}
}
