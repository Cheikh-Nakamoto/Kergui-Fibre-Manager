package httpkit

import "testing"

// RouteIP is the machine's address towards the box (#137): the source
// address of a UDP "connection", which sends nothing. Loopback only here, so
// the test never depends on the real network.
func TestRouteIP(t *testing.T) {
	for _, tc := range []struct {
		name, baseURL, want string
	}{
		{"loopback box with a port", "http://127.0.0.1:8081", "127.0.0.1"},
		{"loopback box without a port", "https://127.0.0.1/", "127.0.0.1"},
		{"no host", "http://", ""},
		{"not a URL", "://nope", ""},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := RouteIP(tc.baseURL)
			if tc.want == "" {
				if !got.IsZero() {
					t.Fatalf("RouteIP(%q) = %s, want none", tc.baseURL, got)
				}
				return
			}
			if got.String() != tc.want {
				t.Fatalf("RouteIP(%q) = %q, want %q", tc.baseURL, got.String(), tc.want)
			}
		})
	}
}
