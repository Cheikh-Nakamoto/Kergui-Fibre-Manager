package security

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// loginPath is the kernel's back-office sign-in route.
const loginPath = "/api/v1/auth/login"

// loginBodyCap is how much of a sign-in body is kept to read the account
// from. A real one is well under it; a longer one is read by the handler as
// usual, only the account is then unknown.
const loginBodyCap = 4 << 10

// limitedPrefixes are the routes behind a rate limiter (internal/hub/app's
// routes), as reported to Blocked. The redeem route is the only limited one
// under /relay/v1/.
var limitedPrefixes = []string{
	"/api/v1/auth/",
	"/relay/v1/pair/redeem",
	"/whatsapp/v1/",
	"/licensing/v1/",
	"/releases/v1/",
	"/diagnostics/v1/",
}

// Middleware observes each response status and tells obs; it never changes
// the response. clientIP is the rate limiter's key, so an alert names the
// same address the limiter counted.
//
// What counts:
//   - POST /api/v1/auth/login: 2xx is LoginSucceeded; 401, the kernel's
//     INVALID_CREDENTIALS (unknown email or wrong password), is LoginFailed.
//     400 (malformed), 403 (right password, inactive account), 429 and 5xx
//     are not a wrong password. The account is the "email" of the JSON body.
//   - 429 on a limited prefix is Blocked with that prefix.
//   - 401 under /relay/v1/ (except pair/redeem) is a refused agent token, and
//     404 under /whatsapp/v1/ a wrong webhook path secret: Denied.
//
// obs is called after the handler has returned, in the request goroutine.
func Middleware(obs Observer, clientIP func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			login := r.Method == http.MethodPost && r.URL.Path == loginPath
			var body []byte
			if login && r.Body != nil {
				body = teeBody(r)
			}
			rec := &statusWriter{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			observe(r, rec.code(), body, obs, clientIP)
		})
	}
}

func observe(r *http.Request, code int, body []byte, obs Observer, clientIP func(*http.Request) string) {
	ctx := r.Context()
	path := r.URL.Path
	switch {
	case code == http.StatusTooManyRequests:
		for _, p := range limitedPrefixes {
			if strings.HasPrefix(path, p) {
				obs.Blocked(ctx, clientIP(r), p)
				return
			}
		}
	case r.Method == http.MethodPost && path == loginPath:
		if code >= 200 && code < 300 {
			obs.LoginSucceeded(ctx, account(body), clientIP(r))
		} else if code == http.StatusUnauthorized {
			obs.LoginFailed(ctx, account(body), clientIP(r))
		}
	case code == http.StatusUnauthorized && strings.HasPrefix(path, "/relay/v1/") && path != "/relay/v1/pair/redeem":
		obs.Denied(ctx, clientIP(r))
	case code == http.StatusNotFound && strings.HasPrefix(path, "/whatsapp/v1/"):
		obs.Denied(ctx, clientIP(r))
	}
}

// teeBody reads up to loginBodyCap+1 bytes of r.Body and puts them back in
// front of the rest, so the handler reads exactly what the client sent. It
// returns the bytes read, or nil when the body is longer than the cap.
func teeBody(r *http.Request) []byte {
	head, _ := io.ReadAll(io.LimitReader(r.Body, loginBodyCap+1))
	r.Body = readCloser{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	if len(head) > loginBodyCap {
		return nil
	}
	return head
}

type readCloser struct {
	io.Reader
	io.Closer
}

// account is the "email" of a sign-in body, or "" when it cannot be read.
func account(body []byte) string {
	var req struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	return req.Email
}

// statusWriter remembers the status the handler sent and passes everything
// through untouched.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	// 1xx are informational; the response's status is the first final one.
	if s.status == 0 && code >= 200 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

// Flush keeps the wrapped writer an http.Flusher for handlers that assert
// it (the back-office's payment stream). It is a no-op when the underlying
// writer cannot flush, as http.ResponseController would report.
func (s *statusWriter) Flush() { _ = s.FlushError() }

// FlushError is what http.ResponseController calls first, so its caller
// still learns when the underlying writer cannot flush.
func (s *statusWriter) FlushError() error {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return http.NewResponseController(s.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the underlying writer
// (deadlines, hijacking, full-duplex).
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// code is the response's status: 200 when the handler wrote nothing.
func (s *statusWriter) code() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}
