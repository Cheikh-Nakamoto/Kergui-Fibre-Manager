package app

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/agile-factory/kernel/kernel/health"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/config"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/security"
)

// ipObserver records the IP of each Blocked call.
type ipObserver struct {
	mu  sync.Mutex
	ips []string
}

func (o *ipObserver) LoginSucceeded(context.Context, string, string) {}
func (o *ipObserver) LoginFailed(context.Context, string, string)    {}
func (o *ipObserver) Denied(context.Context, string)                 {}
func (o *ipObserver) Blocked(_ context.Context, ip, _ string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ips = append(o.ips, ip)
}

// The security middleware keys its alerts like the rate limiter: behind
// Cloudflare, the client is CF-Connecting-IP, not the proxy's address.
func TestSecurityMiddlewareClientIP(t *testing.T) {
	cases := []struct {
		name  string
		trust bool
		want  string
	}{
		{"behind Cloudflare", true, "203.0.113.7"},
		{"not trusting Cloudflare", false, "10.0.0.1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			obs := &ipObserver{}
			h := security.Middleware(obs, clientIP(c.trust, ""))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
			req.RemoteAddr = "10.0.0.1:4321"
			req.Header.Set("CF-Connecting-IP", "203.0.113.7")
			h.ServeHTTP(httptest.NewRecorder(), req)
			if len(obs.ips) != 1 || obs.ips[0] != c.want {
				t.Fatalf("Blocked IPs = %v, want [%s]", obs.ips, c.want)
			}
		})
	}
}

// routes() wraps the whole API in the security middleware when the alerts
// are on, and leaves it alone when they are off or no observer is given.
func TestSecurityRoutesWiring(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		obs     bool
		want    bool
	}{
		{"on", true, true, true},
		{"switched off", false, true, false},
		{"no observer", true, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Config{JWTSecret: strings.Repeat("s", 48), Security: security.DefaultConfig()}
			cfg.Security.Enabled = c.enabled
			obs := &ipObserver{}
			d := routeDeps{cfg: cfg, log: slog.New(slog.DiscardHandler), health: health.New(health.Config{})}
			if c.obs {
				d.security = obs
			}
			h := routes(d)
			// Past the auth budget's burst, the limiter answers 429.
			for range authBurst + 1 {
				req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
				req.RemoteAddr = "198.51.100.9:1234"
				h.ServeHTTP(httptest.NewRecorder(), req)
			}
			obs.mu.Lock()
			got := len(obs.ips) > 0
			obs.mu.Unlock()
			if got != c.want {
				t.Fatalf("observer saw a 429: %v, want %v (ips %v)", got, c.want, obs.ips)
			}
		})
	}
}
