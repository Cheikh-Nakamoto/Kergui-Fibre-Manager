// Package httpkit provides a small, shared HTTP session helper for router
// gateways: a cookie-jar-backed client, relative-URL resolution, and cookie
// inspection. It deliberately knows nothing about any particular router.
package httpkit

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

const defaultTimeout = 15 * time.Second

// Session is a stateful HTTP conversation with one router. The cookie jar keeps
// the session (SID/CSRF) across requests, exactly as a browser would.
type Session struct {
	mu     sync.Mutex // guards base: a redirect to https moves it (follow)
	base   *url.URL
	client *http.Client
}

// NewSession builds a session for baseURL. InsecureTLS, when set, skips
// certificate verification for THIS router only (home routers ship self-signed
// certs); it never affects anything else.
func NewSession(baseURL string, opts port.RouterOptions) (*Session, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return nil, err
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	// Proxy from environment is kept (ProxyFromEnvironment); LAN/localhost hosts
	// are excluded by NO_PROXY, so router traffic goes direct.
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if d := dialer(opts, timeout); d != nil {
		tr.DialContext = d.DialContext
	}
	if opts.InsecureTLS {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 — router self-signed cert, opt-in
		if opts.PinSHA256 != "" {
			tr.TLSClientConfig.VerifyConnection = verifyPin(opts.PinSHA256)
		}
	}
	return &Session{
		base:   u,
		client: &http.Client{Timeout: timeout, Jar: jar, Transport: tr},
	}, nil
}

// dialer is the Transport's dialer: nil for the default one, when neither a
// socket control nor a connection timeout of its own is asked for. The
// connection is bounded by DialTimeout when set (and shorter than timeout),
// else by timeout.
func dialer(opts port.RouterOptions, timeout time.Duration) *net.Dialer {
	if opts.DialControl == nil && opts.DialTimeout <= 0 {
		return nil
	}
	connect := timeout
	if opts.DialTimeout > 0 && opts.DialTimeout < timeout {
		connect = opts.DialTimeout
	}
	return &net.Dialer{Timeout: connect, KeepAlive: 30 * time.Second, Control: opts.DialControl}
}

// BaseURL returns the base URL: the configured one, or its https form once
// the router sent a request there (follow).
func (s *Session) BaseURL() string { return s.baseURL().String() }

// Secure reports whether the session talks to the router over https.
func (s *Session) Secure() bool { return s.baseURL().Scheme == "https" }

func (s *Session) baseURL() *url.URL {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := *s.base
	return &u
}

// follow moves the session to https when the router redirected a request
// there on its own host, as a browser stays on the page it was sent to. A
// ZTE F6600P answers its API on http but sends "/" to https, where its
// session cookie lives (SID_HTTPS_, Secure): a session left on http would
// log in on one side and read the other, and never see that cookie.
func (s *Session) follow(final *url.URL) {
	if final == nil || final.Scheme != "https" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.base.Scheme == "http" && strings.EqualFold(final.Hostname(), s.base.Hostname()) {
		s.base.Scheme = "https"
		s.base.Host = final.Host
	}
}

func (s *Session) resolve(rel string) (string, error) {
	r, err := url.Parse(rel)
	if err != nil {
		return "", err
	}
	return s.baseURL().ResolveReference(r).String(), nil
}

// Get fetches a relative URL, returning the body and HTTP status.
func (s *Session) Get(ctx context.Context, rel string) (body []byte, status int, err error) {
	abs, err := s.resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, abs, nil)
	if err != nil {
		return nil, 0, err
	}
	return s.do(req)
}

// PostForm submits a urlencoded form to a relative URL.
func (s *Session) PostForm(ctx context.Context, rel string, form url.Values) (body []byte, status int, err error) {
	abs, err := s.resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, abs, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.do(req)
}

// PostRaw submits a pre-encoded body with Content-Type application/x-www-form-urlencoded.
func (s *Session) PostRaw(ctx context.Context, rel string, body string) ([]byte, int, error) {
	abs, err := s.resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, abs, strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return s.do(req)
}

// PostRawWithHeaders submits a pre-encoded body with custom headers.
func (s *Session) PostRawWithHeaders(ctx context.Context, rel string, body string, headers map[string]string) ([]byte, int, error) {
	abs, err := s.resolve(rel)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, abs, strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return s.do(req)
}

func (s *Session) do(req *http.Request) ([]byte, int, error) {
	counted(req.Context())
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	s.follow(resp.Request.URL)
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)) // cap at 8 MiB
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return b, resp.StatusCode, nil
}

// Probe performs a single stateless GET for discovery, returning status, headers
// and body. It is non-destructive and never authenticates. It respects the same
// TLS/proxy rules as a Session.
func Probe(ctx context.Context, baseURL, rel string, opts port.RouterOptions) (status int, header http.Header, body []byte, err error) {
	s, err := NewSession(baseURL, opts)
	if err != nil {
		return 0, nil, nil, err
	}
	abs, err := s.resolve(rel)
	if err != nil {
		return 0, nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, abs, nil)
	if err != nil {
		return 0, nil, nil, err
	}
	counted(ctx)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	return resp.StatusCode, resp.Header, b, nil
}

// HasCookie reports whether the jar holds a non-empty cookie with the given name
// for the base URL — the usual signal that a login established a session.
func (s *Session) HasCookie(name string) bool {
	for _, c := range s.client.Jar.Cookies(s.baseURL()) {
		if c.Name == name && c.Value != "" {
			return true
		}
	}
	return false
}

// ErrPinMismatch reports that the router presented a certificate other than the
// pinned one: either the box was reset or someone is in the middle.
var ErrPinMismatch = errors.New("router certificate does not match the pinned fingerprint")

// CertFingerprint returns the hex SHA-256 of a DER certificate, the form
// RouterOptions.PinSHA256 expects.
func CertFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// ProbeFingerprint opens a TLS connection to baseURL, without trusting the
// certificate, and returns the fingerprint a caller would pin. It is how a
// phone learns the box's identity the first time, and how a relay reports
// which box it is in front of on every heartbeat.
func ProbeFingerprint(ctx context.Context, baseURL string, timeout time.Duration) (string, error) {
	return ProbeFingerprintVia(ctx, baseURL, timeout, nil)
}

// ProbeFingerprintVia is ProbeFingerprint with a socket control
// (RouterOptions.DialControl): a phone relay probes the box over its home
// Wi-Fi only.
func ProbeFingerprintVia(ctx context.Context, baseURL string, timeout time.Duration, control func(network, address string, c syscall.RawConn) error) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("httpkit: not an https URL: %q", baseURL)
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "443")
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: timeout, Control: control},
		Config:    &tls.Config{InsecureSkipVerify: true}, // #nosec G402 — the certificate is read to pin it, not trusted
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return "", fmt.Errorf("httpkit: TLS probe: %w", err)
	}
	defer conn.Close()
	certs := conn.(*tls.Conn).ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", errors.New("httpkit: the router presented no certificate")
	}
	return CertFingerprint(certs[0].Raw), nil
}

func verifyPin(want string) func(tls.ConnectionState) error {
	want = strings.ToLower(strings.ReplaceAll(want, ":", ""))
	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return ErrPinMismatch
		}
		if got := CertFingerprint(cs.PeerCertificates[0].Raw); got != want {
			return fmt.Errorf("%w: got %s", ErrPinMismatch, got)
		}
		return nil
	}
}
