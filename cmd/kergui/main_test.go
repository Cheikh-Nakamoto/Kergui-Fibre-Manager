package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/adapter/controller/cli"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/infra/config"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// Issue #142: the composition root gives `kergui serve` the reserved Wi-Fi.
// It used to answer GET /api/wifi/lock 501 at every look of the PC relay.
// The real build, against the F6600P mock: `kergui login`, then
// `kergui serve`.
func TestServe_AnswersTheReservedWiFi(t *testing.T) {
	box := mockrouter.NewF6600P("admin", "admin")
	srv := httptest.NewServer(box.Handler())
	t.Cleanup(srv.Close)
	t.Setenv(config.EnvMasterKey, "test-master-key")
	dir := t.TempDir()
	common := []string{"--router", srv.URL, "--adapter", "zte_f6600p",
		"--db", filepath.Join(dir, "kergui.db"), "--log-file", filepath.Join(dir, "kergui.log")}

	app := cli.New(build)
	app.Out, app.Err = io.Discard, io.Discard
	ctx, cancel := context.WithCancel(context.Background())
	if code := app.Run(ctx, append([]string{"login", "--password", "admin"}, common...)); code != 0 {
		t.Fatalf("kergui login = %d", code)
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	done := make(chan int, 1)
	go func() {
		done <- app.Run(ctx, append([]string{"serve", "--addr", addr, "--meter-interval", "0"}, common...))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("kergui serve did not stop")
		}
	})

	var (
		status int
		body   map[string]any
	)
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get("http://" + addr + "/api/wifi/lock")
		if err == nil {
			status, body = resp.StatusCode, nil
			_ = json.NewDecoder(resp.Body).Decode(&body)
			_ = resp.Body.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("kergui serve is not listening: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status != http.StatusOK || body["state"] != "open" {
		t.Fatalf("GET /api/wifi/lock = %d %v, want 200 and the mock's Wi-Fi open", status, body)
	}
	if aps, _ := body["aps"].([]any); len(aps) == 0 {
		t.Fatalf("GET /api/wifi/lock lists no network: %v", body)
	}
}
