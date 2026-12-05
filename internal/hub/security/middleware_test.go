package security

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// call is one Observer call, flattened for comparison.
type call struct {
	Method  string
	Account string
	IP      string
	Route   string
}

type fakeObserver struct {
	mu    sync.Mutex
	calls []call
}

func (f *fakeObserver) add(c call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
}

func (f *fakeObserver) LoginSucceeded(_ context.Context, account, ip string) {
	f.add(call{Method: "LoginSucceeded", Account: account, IP: ip})
}

func (f *fakeObserver) LoginFailed(_ context.Context, account, ip string) {
	f.add(call{Method: "LoginFailed", Account: account, IP: ip})
}

func (f *fakeObserver) Blocked(_ context.Context, ip, route string) {
	f.add(call{Method: "Blocked", IP: ip, Route: route})
}

func (f *fakeObserver) Denied(_ context.Context, ip string) {
	f.add(call{Method: "Denied", IP: ip})
}

func (f *fakeObserver) got() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]call(nil), f.calls...)
}

func remoteIP(r *http.Request) string { return "198.51.100.9" }

func TestMiddlewareKeepsResponseIdentical(t *testing.T) {
	big := strings.Repeat("x", 10_000)
	handlers := map[string]http.HandlerFunc{
		"json 201 with headers": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Add("X-Multi", "a")
			w.Header().Add("X-Multi", "b")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"ok":true}`)
		},
		"not found":       http.NotFound,
		"nothing written": func(w http.ResponseWriter, r *http.Request) {},
		"write without header": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, "hello")
		},
		"429 with retry-after": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "too many", http.StatusTooManyRequests)
		},
		"header set after write is ignored": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			w.WriteHeader(http.StatusOK) // superfluous, must stay ignored
			w.Header().Set("X-Late", "1")
			_, _ = io.WriteString(w, "no")
		},
		"echo body": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_, _ = w.Write(b)
		},
		"flusher": func(w http.ResponseWriter, r *http.Request) {
			f, ok := w.(http.Flusher)
			if !ok {
				http.Error(w, "no flusher", http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, "part1")
			f.Flush()
			_, _ = io.WriteString(w, "part2")
		},
		"response controller": func(w http.ResponseWriter, r *http.Request) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = io.WriteString(w, "flushed")
		},
	}
	paths := []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/auth/login", `{"email":"a@b.c","password":"p"}`},
		{http.MethodPost, "/api/v1/auth/login", `{"email":"a@b.c","password":"` + big + `"}`},
		{http.MethodGet, "/relay/v1/commands", ""},
		{http.MethodPost, "/whatsapp/v1/inbound/s", "x"},
		{http.MethodGet, "/other", ""},
	}
	for name, h := range handlers {
		for _, p := range paths {
			t.Run(name+" "+p.path, func(t *testing.T) {
				plain := httptest.NewRecorder()
				h.ServeHTTP(plain, httptest.NewRequest(p.method, p.path, strings.NewReader(p.body)))

				wrapped := httptest.NewRecorder()
				Middleware(&fakeObserver{}, remoteIP)(h).ServeHTTP(wrapped, httptest.NewRequest(p.method, p.path, strings.NewReader(p.body)))

				if plain.Code != wrapped.Code {
					t.Errorf("status: plain %d, wrapped %d", plain.Code, wrapped.Code)
				}
				if !reflect.DeepEqual(plain.Header(), wrapped.Header()) {
					t.Errorf("headers: plain %v, wrapped %v", plain.Header(), wrapped.Header())
				}
				if plain.Body.String() != wrapped.Body.String() {
					t.Errorf("body: plain %q, wrapped %q", plain.Body.String(), wrapped.Body.String())
				}
				if plain.Flushed != wrapped.Flushed {
					t.Errorf("flushed: plain %v, wrapped %v", plain.Flushed, wrapped.Flushed)
				}
			})
		}
	}
}

func status(code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Read the body like a real handler, so the tee is exercised.
		_, _ = io.ReadAll(r.Body)
		w.WriteHeader(code)
	}
}

func TestMiddlewareClassifies(t *testing.T) {
	const ip = "198.51.100.9"
	login := `{"email":"Admin@Example.com","password":"secret"}`
	cases := []struct {
		name         string
		method, path string
		body         string
		handler      http.Handler
		want         []call
	}{
		{"login ok", "POST", "/api/v1/auth/login", login, status(200),
			[]call{{Method: "LoginSucceeded", Account: "Admin@Example.com", IP: ip}}},
		{"login ok without WriteHeader", "POST", "/api/v1/auth/login", login,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.ReadAll(r.Body); _, _ = w.Write([]byte("{}")) }),
			[]call{{Method: "LoginSucceeded", Account: "Admin@Example.com", IP: ip}}},
		{"login bad password", "POST", "/api/v1/auth/login", login, status(401),
			[]call{{Method: "LoginFailed", Account: "Admin@Example.com", IP: ip}}},
		{"login bad password, unreadable body", "POST", "/api/v1/auth/login", "not json", status(401),
			[]call{{Method: "LoginFailed", Account: "", IP: ip}}},
		{"login bad password, body over the cap", "POST", "/api/v1/auth/login",
			`{"email":"a@b.c","password":"` + strings.Repeat("p", 5000) + `"}`, status(401),
			[]call{{Method: "LoginFailed", Account: "", IP: ip}}},
		{"login handler ignores body", "POST", "/api/v1/auth/login", login,
			http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }),
			[]call{{Method: "LoginFailed", Account: "Admin@Example.com", IP: ip}}},
		{"login malformed is not a failure", "POST", "/api/v1/auth/login", login, status(400), nil},
		{"login inactive account is not a failure", "POST", "/api/v1/auth/login", login, status(403), nil},
		{"login server error is not a failure", "POST", "/api/v1/auth/login", login, status(500), nil},
		{"login GET is not a login", "GET", "/api/v1/auth/login", "", status(200), nil},
		{"login 429 is blocked, not failed", "POST", "/api/v1/auth/login", login, status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/api/v1/auth/"}}},
		{"other auth route 401", "POST", "/api/v1/auth/refresh", `{}`, status(401), nil},
		{"auth 429", "POST", "/api/v1/auth/refresh", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/api/v1/auth/"}}},
		{"redeem 429", "POST", "/relay/v1/pair/redeem", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/relay/v1/pair/redeem"}}},
		{"whatsapp 429", "POST", "/whatsapp/v1/inbound/x", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/whatsapp/v1/"}}},
		{"licensing 429", "POST", "/licensing/v1/buy", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/licensing/v1/"}}},
		{"releases 429", "GET", "/releases/v1/latest", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/releases/v1/"}}},
		{"diagnostics 429", "POST", "/diagnostics/v1/reports", "", status(429),
			[]call{{Method: "Blocked", IP: ip, Route: "/diagnostics/v1/"}}},
		{"429 off a limited prefix", "GET", "/api/v1/tenants/t/devices", "", status(429), nil},
		{"429 on the relay outside redeem", "GET", "/relay/v1/commands", "", status(429), nil},
		{"relay bad token", "GET", "/relay/v1/commands", "", status(401),
			[]call{{Method: "Denied", IP: ip}}},
		{"relay revoked token is not a probe", "GET", "/relay/v1/commands", "", status(410), nil},
		{"relay ok", "POST", "/relay/v1/heartbeat", "", status(200), nil},
		{"relay 404 is not a token refusal", "GET", "/relay/v1/trust", "", status(404), nil},
		{"redeem 401 is not a token refusal", "POST", "/relay/v1/pair/redeem", "", status(401), nil},
		{"webhook wrong secret", "POST", "/whatsapp/v1/inbound/nope", "", status(404),
			[]call{{Method: "Denied", IP: ip}}},
		{"webhook ok", "POST", "/whatsapp/v1/inbound/good", "", status(200), nil},
		{"webhook wrong method", "GET", "/whatsapp/v1/inbound/good", "", status(405), nil},
		{"member 401 is not a refusal here", "GET", "/api/v1/tenants/t", "", status(401), nil},
		{"plain 404", "GET", "/nothing", "", status(404), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			obs := &fakeObserver{}
			req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
			Middleware(obs, remoteIP)(c.handler).ServeHTTP(httptest.NewRecorder(), req)
			if got := obs.got(); !reflect.DeepEqual(got, c.want) {
				t.Errorf("calls = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestMiddlewareLoginBodyReachesHandlerUnchanged(t *testing.T) {
	for _, body := range []string{
		`{"email":"a@b.c","password":"p"}`,
		`{"email":"a@b.c","password":"` + strings.Repeat("p", 9000) + `"}`,
		"",
	} {
		var seen string
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			seen = string(b)
			w.WriteHeader(http.StatusUnauthorized)
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
		Middleware(&fakeObserver{}, remoteIP)(h).ServeHTTP(httptest.NewRecorder(), req)
		if seen != body {
			t.Errorf("handler saw %d bytes, want %d", len(seen), len(body))
		}
	}
}

func TestMiddlewareUsesClientIP(t *testing.T) {
	obs := &fakeObserver{}
	key := func(r *http.Request) string { return r.Header.Get("X-Test-IP") }
	req := httptest.NewRequest(http.MethodGet, "/relay/v1/commands", nil)
	req.Header.Set("X-Test-IP", "203.0.113.5")
	Middleware(obs, key)(status(401)).ServeHTTP(httptest.NewRecorder(), req)
	want := []call{{Method: "Denied", IP: "203.0.113.5"}}
	if got := obs.got(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls = %+v, want %+v", got, want)
	}
}
