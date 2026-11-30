package handler

import (
	"testing"
	"time"
)

// TestCallerWait: GET router/commands/{id}?wait= (#153) takes seconds, as
// the app sends them (wait=25), or a Go duration, as the relay's long poll
// does (wait=25s); never more than the relay's own long poll, nothing for
// what it cannot read.
func TestCallerWait(t *testing.T) {
	const ceiling = 25 * time.Second
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", 0},
		{"25", 25 * time.Second},
		{"3", 3 * time.Second},
		{"25s", 25 * time.Second},
		{"1500ms", 1500 * time.Millisecond},
		{"0", 0},
		{"-5", 0},
		{"-1s", 0},
		{"60", ceiling},
		{"10m", ceiling},
		{"soon", 0},
		{"2.5", 0},
	} {
		if got := callerWait(tc.raw, ceiling); got != tc.want {
			t.Errorf("callerWait(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
