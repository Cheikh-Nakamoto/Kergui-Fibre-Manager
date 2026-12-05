package app

import (
	"log/slog"
	"net"
	"net/http"
	"strings"

	deliveryhttp "github.com/agile-factory/kernel/delivery/http"
	"github.com/agile-factory/kernel/delivery/http/middleware"
	"github.com/agile-factory/kernel/kernel/health"
	"github.com/agile-factory/kernel/kernel/ratelimit"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/config"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/security"
)

// registrar is what every kernel module (and every hub module) exposes.
type registrar interface {
	RegisterRoutes(mux *http.ServeMux)
}

// relayRegistrar is the hub's own addition: the /relay/v1 surface a relay
// calls with its kga_ token instead of a user's JWT.
type relayRegistrar interface {
	RegisterRelayRoutes(mux *http.ServeMux)
}

// webhookRegistrar is the messaging provider's inbound surface. It carries
// no user token: the secret in its path is what authenticates the caller,
// because the provider of the pilot does not sign its calls.
type webhookRegistrar interface {
	RegisterWebhookRoutes(mux *http.ServeMux)
}

type routeDeps struct {
	cfg    config.Config
	log    *slog.Logger
	health *health.Checker
	public []registrar        // no token: /api/v1/auth/*
	member []registrar        // Bearer access token required
	relay  []relayRegistrar   // agent token required, checked by the module
	hooks  []webhookRegistrar // provider webhooks, authenticated by a path secret
	// licensing is the RFC-006 surface: its own session tokens and
	// NabooPay's signed webhook, so no kernel JWT. nil when it is off.
	licensing registrar
	// licensingMore are other modules' routes behind the licensing session
	// (the complaints, issue #82), on the same mux and budget.
	licensingMore []licensingRegistrar
	// releases is the website APK's updates (issue #71): CI's declaration
	// with its own token and the app's anonymous check, so no kernel JWT.
	releases publicRegistrar
	// diagnostics is the app's error reports (issue #174): sent before any
	// sign-in, so no kernel JWT either.
	diagnostics publicRegistrar
	// security watches every response for signs of an attack (issue #181).
	// nil, or alerts turned off, leaves the handler unwrapped.
	security security.Observer
}

// licensingRegistrar is a module's surface behind the licensing session
// (kgs_), mounted next to the licensing module's own routes.
type licensingRegistrar interface {
	RegisterLicensingRoutes(mux *http.ServeMux)
}

// publicRegistrar is a module's surface that carries no user token and
// authenticates, if at all, by its own means.
type publicRegistrar interface {
	RegisterPublicRoutes(mux *http.ServeMux)
}

// Auth endpoint budget per client IP: one request per second, bursts of 10.
const (
	authRate  = 1
	authBurst = 10
	// Pairing budget per client IP. A code is 128 bits, so guessing is
	// hopeless anyway; this is there to keep the route from being used as
	// a free oracle.
	pairRate  = 1
	pairBurst = 5
	// Purchase page budget per client IP, on top of the licensing one:
	// each submission can create an account and opens a NabooPay
	// checkout. Five in a row, then one every ten seconds, is plenty for a
	// person correcting a typo.
	buyRate  = 0.1
	buyBurst = 5
	// Release budget per client IP: a phone checks at most every few
	// hours, but many share one address behind a carrier's NAT.
	releasesRate  = 1
	releasesBurst = 20
	// Error report budget per client IP: a phone reports only a blocking
	// failure, at most 20 a day (the module's own cap), but many share one
	// address behind a carrier's NAT.
	diagnosticsRate  = 1
	diagnosticsBurst = 20
)

// routes splits the API in two muxes. The kernel's handlers read the caller
// from the request context but do not check the token themselves, so every
// route except /api/v1/auth/* goes through middleware.Auth. The root mux only
// forwards the prefixes listed here: kernel routes registered elsewhere (the
// super-admin POST /admin/v1/tenants) are unreachable on purpose.
func routes(d routeDeps) http.Handler {
	public := http.NewServeMux()
	for _, r := range d.public {
		r.RegisterRoutes(public)
	}
	member := http.NewServeMux()
	for _, r := range d.member {
		r.RegisterRoutes(member)
	}

	// The relay surface authenticates with an agent token, which its own
	// middleware resolves, so it must not go through middleware.Auth. Only
	// pair/redeem is unauthenticated, and it is rate-limited: it is the one
	// route where a caller with no credentials can create something.
	relayMux := http.NewServeMux()
	for _, r := range d.relay {
		r.RegisterRelayRoutes(relayMux)
	}

	hookMux := http.NewServeMux()
	for _, r := range d.hooks {
		r.RegisterWebhookRoutes(hookMux)
	}

	limiter := ratelimit.Middleware(ratelimit.New(authRate, authBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
	pairLimiter := ratelimit.Middleware(ratelimit.New(pairRate, pairBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
	authed := middleware.Auth(d.cfg.JWTSecret)(member)

	root := http.NewServeMux()
	root.HandleFunc("GET /health", d.health.LivenessHandler)
	root.HandleFunc("GET /ready", d.health.ReadinessHandler)
	root.Handle("/api/v1/auth/", limiter(public))
	root.Handle("/api/v1/", authed)
	root.Handle("/api/v2/", authed)
	root.Handle("/relay/v1/", relayMux)
	root.Handle("POST /relay/v1/pair/redeem", pairLimiter(relayMux))
	// The inbound webhook is rate-limited like the unauthenticated routes:
	// its path secret is long, but a route that can block a device is not
	// one to leave unmetered.
	root.Handle("/whatsapp/v1/", limiter(hookMux))
	if d.licensing != nil {
		// Its own budget: the sign-in routes are open to anyone, and a
		// household's phones refreshing tokens must not eat the auth one.
		licensingMux := http.NewServeMux()
		d.licensing.RegisterRoutes(licensingMux)
		for _, r := range d.licensingMore {
			r.RegisterLicensingRoutes(licensingMux)
		}
		licensingLimiter := ratelimit.Middleware(ratelimit.New(authRate, authBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
		buyLimiter := ratelimit.Middleware(ratelimit.NewRate(buyRate, buyBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
		root.Handle("/licensing/v1/", licensingLimiter(licensingMux))
		// The public purchase page's form: both budgets apply.
		root.Handle("POST /licensing/v1/buy", buyLimiter(licensingLimiter(licensingMux)))
	}
	if d.releases != nil {
		// Its own budget, so phones checking for an update never eat the
		// sign-in one.
		releasesMux := http.NewServeMux()
		d.releases.RegisterPublicRoutes(releasesMux)
		releasesLimiter := ratelimit.Middleware(ratelimit.New(releasesRate, releasesBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
		root.Handle("/releases/v1/", releasesLimiter(releasesMux))
	}
	if d.diagnostics != nil {
		// Its own budget too: a household failing to connect its box must
		// not eat the update check's, nor the sign-in's.
		diagnosticsMux := http.NewServeMux()
		d.diagnostics.RegisterPublicRoutes(diagnosticsMux)
		diagnosticsLimiter := ratelimit.Middleware(ratelimit.New(diagnosticsRate, diagnosticsBurst), clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))
		root.Handle("/diagnostics/v1/", diagnosticsLimiter(diagnosticsMux))
	}
	var h http.Handler = root
	if d.security != nil && d.cfg.Security.Enabled {
		// Inside the global middlewares, so it sees the status the client
		// gets from the hub's own routes, keyed on the rate limits' IP.
		h = security.Middleware(d.security, clientIP(d.cfg.TrustCloudflare, d.cfg.ClientIPHeader))(root)
	}
	return deliveryhttp.ApplyGlobalMiddlewares(h, d.log)
}

// clientIP keys the rate limiter. The kernel's IPKeyFn trusts the leftmost
// X-Forwarded-For entry, which any client can set; here the only headers
// trusted are CF-Connecting-IP, when the hub sits behind Cloudflare (which
// overwrites it), and the one named by KERGUI_HUB_CLIENT_IP_HEADER, which
// the deployment's own proxy sets (Traefik's X-Real-Ip on Dokploy). Without
// either, every client behind the proxy shares one budget.
func clientIP(trustCloudflare bool, header string) func(*http.Request) string {
	return func(r *http.Request) string {
		if trustCloudflare {
			if ip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); ip != "" {
				return ip
			}
		}
		if header != "" {
			if ip := strings.TrimSpace(r.Header.Get(header)); ip != "" && net.ParseIP(ip) != nil {
				return ip
			}
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return r.RemoteAddr
		}
		return host
	}
}
