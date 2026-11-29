package handler

import (
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// TestMayCarry: POST router/commands carries the relay's allow-list for
// issue #50, and nothing else (the relay checks again).
func TestMayCarry(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/api/usage", true},
		{"GET", "/api/wifi/ssids", true},
		{"GET", "/api/wifi/blocked", true},
		{"PATCH", "/api/wifi/ssids/DEV.WIFI.AP1", true},
		{"POST", "/api/devices/ac:bb:cc:00:00:22/wifi-block", true},
		{"POST", "/api/devices/ac:bb:cc:00:00:22/wifi-unblock", true},
		{"POST", "/api/internet/cut", true},
		{"POST", "/api/internet/restore", true},
		{"POST", "/api/labels", true},
		{"GET", "/api/labels", false},
		{"POST", "/api/labels/x", false},

		{"POST", "/api/login", false},
		{"GET", "/api/discover", false},
		{"GET", "/api/usage?period=2026-01", false},
		{"GET", "/api/usage/devices/ac:bb:cc:00:00:22", false},
		{"PATCH", "/api/wifi/ssids/../../login", false},
		{"PATCH", "/api/wifi/ssids/", false},
		{"PATCH", "/api/wifi/ssids/a/b", false},
		{"POST", "/api/devices//wifi-block", false},
		{"GET", "/api/internet/cut", false},

		// A lot of reads (#152): GET only; what is in it, mayCarryBatch.
		{"GET", "/api/batch", true},
		{"POST", "/api/batch", false},
	} {
		if got := mayCarry(tc.method, tc.path); got != tc.want {
			t.Errorf("mayCarry(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// TestMayCarryBatch (#152): the hub carries a lot only when it would carry
// each of its reads alone.
func TestMayCarryBatch(t *testing.T) {
	ok, err := trust.BatchBody([]string{"/api/wifi/ssids", "/api/wifi/blocked", "/api/usage", "/api/devices"})
	if err != nil {
		t.Fatal(err)
	}
	if !mayCarryBatch(ok) {
		t.Fatal("a lot of the four remote reads is not carried")
	}
	for name, body := range map[string]string{
		"a write inside":     `{"reads":[{"method":"POST","path":"/api/internet/cut"}]}`,
		"a read not carried": `{"reads":[{"method":"GET","path":"/api/usage"},{"method":"GET","path":"/api/discover"}]}`,
		"a write's path":     `{"reads":[{"method":"GET","path":"/api/labels"}]}`,
		"a lot inside a lot": `{"reads":[{"method":"GET","path":"/api/batch"}]}`,
		"no read":            `{"reads":[]}`,
		"not a lot":          `[]`,
		"nothing":            ``,
	} {
		if mayCarryBatch([]byte(body)) {
			t.Errorf("%s: carried", name)
		}
	}
}
