package httpkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// TestCountRequests: what a refresh costs the box is counted on the
// context (#154), every request made with it, a count taken inside another
// adding to both. Probe is a request to the box too.
func TestCountRequests(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer srv.Close()
	s, err := NewSession(srv.URL, port.RouterOptions{})
	if err != nil {
		t.Fatal(err)
	}

	outer, all := CountRequests(context.Background())
	if _, _, err := s.Get(outer, "/a"); err != nil {
		t.Fatal(err)
	}
	inner, some := CountRequests(outer)
	if _, _, err := s.PostRaw(inner, "/b", "x=1"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := Probe(inner, srv.URL, "/", port.RouterOptions{}); err != nil {
		t.Fatal(err)
	}
	// Without a count nothing is counted, and nothing breaks.
	if _, _, err := s.Get(context.Background(), "/c"); err != nil {
		t.Fatal(err)
	}
	if all.N() != 3 || some.N() != 2 {
		t.Fatalf("counted %d and %d, want 3 and 2", all.N(), some.N())
	}
	var none *RequestCount
	if none.N() != 0 {
		t.Fatal("a nil count is zero")
	}
}
