package httpkit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// A ZTE F6600P answers its API on http but sends "/" to https, where its
// session cookie is Secure (SID_HTTPS_). Once sent there, the session stays
// on https, as a browser does: its next requests go there and it sees the
// cookie. Seen live on an Orange F6600P, 2026-12-01.
func TestFollowsTheRouterToHTTPS(t *testing.T) {
	var secureHits []string
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secureHits = append(secureHits, r.Method+" "+r.URL.RequestURI())
		http.SetCookie(w, &http.Cookie{Name: "SID_HTTPS_", Value: "s3cr3t", Path: "/", Secure: true, HttpOnly: true})
		_, _ = w.Write([]byte("{}"))
	}))
	defer tlsSrv.Close()
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && r.URL.RawQuery == "" {
			http.Redirect(w, r, tlsSrv.URL+"/", http.StatusFound)
			return
		}
		t.Errorf("plain http hit after the move to https: %s %s", r.Method, r.URL.RequestURI())
	}))
	defer plain.Close()

	s, err := NewSession(plain.URL, port.RouterOptions{InsecureTLS: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.Secure() {
		t.Fatal("an http base starts on http")
	}
	ctx := context.Background()
	if _, _, err := s.Get(ctx, "/"); err != nil {
		t.Fatal(err)
	}
	if !s.Secure() || s.BaseURL() != tlsSrv.URL {
		t.Fatalf("base = %s, want %s", s.BaseURL(), tlsSrv.URL)
	}
	if !s.HasCookie("SID_HTTPS_") {
		t.Error("the Secure session cookie is not seen")
	}
	if _, _, err := s.PostRaw(ctx, "/?_type=loginData&_tag=login_entry", "action=login"); err != nil {
		t.Fatal(err)
	}
	if last := secureHits[len(secureHits)-1]; last != "POST /?_type=loginData&_tag=login_entry" {
		t.Errorf("login went %q, want a POST straight to https", last)
	}
}

// A redirect to another host never moves the session: only the router's own
// https counts.
func TestDoesNotFollowAnotherHost(t *testing.T) {
	s, err := NewSession("http://192.168.1.1", port.RouterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.follow(&url.URL{Scheme: "https", Host: "evil.example"})
	s.follow(&url.URL{Scheme: "http", Host: "192.168.1.1:8080"})
	if s.BaseURL() != "http://192.168.1.1" {
		t.Errorf("base moved to %s", s.BaseURL())
	}
}
