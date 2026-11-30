package discovery

import (
	"context"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// Remembered is a DiscoveryPort that keeps which model answers at an address
// for a while (#154). Each use case run on a box whose adapter is not given
// (the app never gives it) asks discovery first: an unauthenticated GET of
// the box's home page on a new connection, a TLS handshake included, six to
// eight times for one screen's reads. What model sits at an address does not
// change in a minute; a box that left is still found out by the session's
// own requests, which answer « router unreachable » as discovery did.
//
// It remembers only when the options carry a page cache
// (port.RouterOptions.PageCache, which the mobile core sets), and only an
// identified model: an unknown box, or an error, is asked again each time.
// The key holds the pin: another certificate is another box.
type Remembered struct {
	inner port.DiscoveryPort
	keep  time.Duration

	mu    sync.Mutex
	known map[string]remembered
}

type remembered struct {
	info domain.RouterInfo
	at   time.Time
}

var _ port.DiscoveryPort = (*Remembered)(nil)

// Remember wraps inner, keeping an identified model for keep.
func Remember(inner port.DiscoveryPort, keep time.Duration) *Remembered {
	return &Remembered{inner: inner, keep: keep, known: map[string]remembered{}}
}

// Discover implements port.DiscoveryPort.
func (r *Remembered) Discover(ctx context.Context, baseURL string, opts port.RouterOptions) (domain.RouterInfo, error) {
	if opts.PageCache <= 0 || r.keep <= 0 {
		return r.inner.Discover(ctx, baseURL, opts)
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	key := baseURL + "|" + opts.PinSHA256
	r.mu.Lock()
	k, ok := r.known[key]
	r.mu.Unlock()
	if ok && now().Sub(k.at) < r.keep {
		return k.info, nil
	}
	info, err := r.inner.Discover(ctx, baseURL, opts)
	if err == nil && info.AdapterID != "" {
		r.mu.Lock()
		r.known[key] = remembered{info: info, at: now()}
		r.mu.Unlock()
	}
	return info, err
}
