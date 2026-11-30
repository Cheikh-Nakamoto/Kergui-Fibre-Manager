package discovery_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/discovery"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/router/catalog"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// TestRemember_KeepsAnIdentifiedModel (#154): with a page cache the model at
// an address is asked once a minute, not once per use case; without one,
// or for a box nobody identified, every time.
func TestRemember_KeepsAnIdentifiedModel(t *testing.T) {
	var hits atomic.Int32
	page := atomic.Value{}
	page.Store(`<html><head><title>ZXHN F6600P</title></head></html>`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(page.Load().(string)))
	}))
	defer srv.Close()

	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	opts := port.RouterOptions{PageCache: 4 * time.Second, Now: func() time.Time { return now }}
	d := discovery.Remember(discovery.New(catalog.New(), fixedClock{}), time.Minute)
	ctx := context.Background()

	for range 3 {
		info, err := d.Discover(ctx, srv.URL, opts)
		if err != nil || info.AdapterID != "zte_f6600p" {
			t.Fatalf("Discover = %+v, %v", info, err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Fatalf("box asked %d times, want 1", n)
	}
	// Another pin is another box.
	if _, err := d.Discover(ctx, srv.URL, port.RouterOptions{PageCache: opts.PageCache, Now: opts.Now, PinSHA256: "ab"}); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 2 {
		t.Fatalf("another pin: box asked %d times, want 2", n)
	}
	// A minute later it is asked again.
	now = now.Add(time.Minute)
	if _, err := d.Discover(ctx, srv.URL, opts); err != nil {
		t.Fatal(err)
	}
	if n := hits.Load(); n != 3 {
		t.Fatalf("a minute later: box asked %d times, want 3", n)
	}
	// Without a page cache, every time.
	for range 2 {
		if _, err := d.Discover(ctx, srv.URL, port.RouterOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := hits.Load(); n != 5 {
		t.Fatalf("no cache: box asked %d times, want 5", n)
	}
	// A box nobody knows is not remembered.
	page.Store(`<html><head><title>Box</title></head></html>`)
	other := discovery.Remember(discovery.New(catalog.New(), fixedClock{}), time.Minute)
	for range 2 {
		if _, err := other.Discover(ctx, srv.URL, opts); err != nil {
			t.Fatal(err)
		}
	}
	if n := hits.Load(); n != 7 {
		t.Fatalf("unknown box: asked %d times, want 7", n)
	}
	// Nor a box that did not answer.
	srv.Close()
	for range 2 {
		if _, err := other.Discover(ctx, srv.URL, opts); err == nil {
			t.Fatal("a closed box answered")
		}
	}
}
