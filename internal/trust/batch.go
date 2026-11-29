package trust

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
)

// A lot of reads (#152). Through the relay a refresh used to send one signed
// command per read: each woke the relay's long poll, took the box, and was
// followed on its own by the phone. A lot is one command, GET PathBatch,
// whose signed body lists the reads; the relay runs them one after the other
// on its single box session and signs one result that carries each answer
// (Result.Reads). Its method is GET, so the scope rules are those of a read:
// a view delegation may send one, the hub's narrow key may not.
//
// Writes never go in a lot: each stays its own command, with its own result.

// PathBatch is the route of a lot of reads.
const PathBatch = "/api/batch"

// MaxBatchReads caps a lot: a refresh reads a handful of routes, never more.
const MaxBatchReads = 8

// BatchRead is one read of a lot. Method is always GET: it is spelt out so
// a lot that names anything else is refused, not quietly read.
type BatchRead struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// Batch is the signed body of GET PathBatch.
type Batch struct {
	Reads []BatchRead `json:"reads"`
}

// ReadResult is one read's answer in a lot's result: what a single command's
// result would have said, path included, so each answer is signed with the
// read it answers.
type ReadResult struct {
	Path       string          `json:"path"`
	Status     int             `json:"status"`
	Body       json.RawMessage `json:"body,omitempty"`
	ServedFrom string          `json:"served_from,omitempty"`
	AsOf       time.Time       `json:"as_of,omitzero"`
}

// BatchBody is the body of a lot reading paths, checked as ParseBatch does.
func BatchBody(paths []string) ([]byte, error) {
	b := Batch{Reads: make([]BatchRead, 0, len(paths))}
	for _, p := range paths {
		b.Reads = append(b.Reads, BatchRead{Method: http.MethodGet, Path: p})
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("trust: encode batch: %w", err)
	}
	if _, err := ParseBatch(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// ParseBatch decodes a lot's body and returns its paths, in order: between
// one and MaxBatchReads reads, each a GET of a clean path with no query, no
// two alike, no lot inside a lot. Which paths the relay may reach is still
// its allow-list's decision.
func ParseBatch(body []byte) ([]string, error) {
	var b Batch
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("%w: batch: %v", ErrMalformed, err)
	}
	if len(b.Reads) == 0 || len(b.Reads) > MaxBatchReads {
		return nil, fmt.Errorf("%w: a batch holds 1 to %d reads, not %d", ErrMalformed, MaxBatchReads, len(b.Reads))
	}
	seen := make(map[string]bool, len(b.Reads))
	paths := make([]string, 0, len(b.Reads))
	for _, r := range b.Reads {
		p := r.Path
		switch {
		case r.Method != http.MethodGet:
			return nil, fmt.Errorf("%w: a batch only reads, not %q %s", ErrMalformed, r.Method, p)
		case !strings.HasPrefix(p, "/api/") || strings.ContainsAny(p, "?#") || path.Clean(p) != p:
			return nil, fmt.Errorf("%w: batch read %q", ErrMalformed, p)
		case p == PathBatch:
			return nil, fmt.Errorf("%w: a batch inside a batch", ErrMalformed)
		case seen[p]:
			return nil, fmt.Errorf("%w: %s twice in a batch", ErrMalformed, p)
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths, nil
}

// NewBatchResult signs the answers to a lot: the lot itself ran (200), each
// read with its own status and body, and served_from / as_of when the relay
// answered it from its last read (#144).
func NewBatchResult(id *Identity, tenantID, cmdID string, epoch int64, reads []ReadResult, now time.Time) (SignedResult, error) {
	out := make([]ReadResult, len(reads))
	for i, r := range reads {
		r.Body = rawOrNull(r.Body)
		if !r.AsOf.IsZero() {
			r.AsOf = r.AsOf.UTC()
		}
		out[i] = r
	}
	return Sign(id, DomainResult, Result{
		TenantID:   tenantID,
		CmdID:      cmdID,
		Epoch:      epoch,
		Status:     http.StatusOK,
		Reads:      out,
		ExecutedAt: now.UTC(),
		KeyID:      id.KeyID(),
	})
}
