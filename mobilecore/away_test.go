package mobilecore

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/mockrouter"
)

// Leaving home and coming back (#136). Through the relay the household's
// names and notes are the ones this phone keeps (GET /api/labels must reach
// the core), this phone is still « Ce téléphone », and a phone that just
// left the Wi-Fi learns it once, not once per read queued behind the first.

// TestLabelsReachTheCore: the app reads its names to send them to the relay
// and to merge them into the relay's list, and applies the relay's newer
// ones. Before #136 the routes were missing from the core's allow-list: a
// 404, so the relay's list showed none of this phone's names.
func TestLabelsReachTheCore(t *testing.T) {
	c, _, _ := gatedCore(t)
	mac := aDevice(t, c)
	if status, body := call(t, c, "PATCH", "/api/devices/"+mac, `{"custom_name":"Bureau de Papa"}`); status != http.StatusOK {
		t.Fatalf("rename = %d %s", status, body)
	}
	status, body := call(t, c, "GET", "/api/labels", "")
	if status != http.StatusOK || !strings.Contains(body, "Bureau de Papa") {
		t.Fatalf("GET /api/labels = %d %s, want 200 with the name", status, body)
	}
	at := time.Now().Add(time.Minute).UTC().Format(time.RFC3339Nano)
	status, body = call(t, c, "POST", "/api/labels", `{"labels":[{"mac":"`+mac+`","name":"Salon","notes":"la télé","at":"`+at+`"}]}`)
	if status != http.StatusOK || !strings.Contains(strings.ToLower(body), strings.ToLower(mac)) {
		t.Fatalf("POST /api/labels = %d %s, want 200 naming the device", status, body)
	}
	if _, body := call(t, c, "GET", "/api/labels", ""); !strings.Contains(body, "Salon") || !strings.Contains(body, "la télé") {
		t.Fatalf("after the relay's later label: %s", body)
	}
}

// TestOpenDeviceSnapshot_MarksThisPhone: away, the relay's list still says
// which device is this phone, as the box's list did at home.
func TestOpenDeviceSnapshot_MarksThisPhone(t *testing.T) {
	c, _, _ := gatedCore(t)
	relay := newRelay(t)
	bundle := bundleWith(t, c, credTenant, relay)
	const phone = "fa:00:00:00:00:86"
	// Learnt at home, from the box's list (markSelf).
	c.self.learn(c.boxID(), phone)
	list := `[{"MAC":"FA:00:00:00:00:86","Hostname":"Tel"},{"MAC":"ac:bb:cc:00:00:22","Hostname":"Laptop-Bureau"}]`
	raw, err := c.OpenDeviceSnapshot(credTenant, bundle, signedSnapshot(t, relay, credTenant, "devices", agentName(0), list, time.Now().UTC()))
	if err != nil {
		t.Fatalf("OpenDeviceSnapshot: %v", err)
	}
	var got struct {
		Devices []markedDevice `json:"devices"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	marks := map[string]markedDevice{}
	for _, d := range got.Devices {
		marks[strings.ToLower(d.MAC)] = d
	}
	if d := marks[phone]; d.Mark != MarkSelf || !d.Approved || d.NewlySeen {
		t.Fatalf("this phone on the relay's list = %+v, want Self, approved, not new", d)
	}
	if d := marks["ac:bb:cc:00:00:22"]; d.Mark != "" {
		t.Fatalf("another device = %+v, want unmarked", d)
	}
}

// goneBox is the mock box behind a switch: gone, it holds each request a
// moment and drops the connection, as a box the phone can no longer reach.
type goneBox struct {
	gone atomic.Bool
	hits atomic.Int64
	seen chan struct{}
	once sync.Once
}

func (g *goneBox) wrap(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.gone.Load() {
			h.ServeHTTP(w, r)
			return
		}
		g.hits.Add(1)
		g.once.Do(func() { close(g.seen) })
		time.Sleep(300 * time.Millisecond)
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
		w.WriteHeader(http.StatusBadGateway)
	})
}

// TestReadsQueuedBehindAGoneBoxAnswerAtOnce: one call at a time reaches the
// box. When the one in front finds the box gone, the reads that waited
// behind it answer « router unreachable » at once instead of each trying
// again; what does not reach the box (the names) still answers, and a read
// asked afterwards tries the box again.
func TestReadsQueuedBehindAGoneBoxAnswerAtOnce(t *testing.T) {
	box := mockrouter.NewF6600P("admin", "s3cret")
	g := &goneBox{seen: make(chan struct{})}
	srv := httptest.NewServer(g.wrap(box.Handler()))
	t.Cleanup(srv.Close)
	c := newCore(t, nil)
	if err := c.Configure(srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if status, body := call(t, c, "POST", "/api/login", `{"username":"admin","password":"s3cret"}`); status != http.StatusOK {
		t.Fatalf("login = %d %s", status, body)
	}
	markedList(t, c)

	g.gone.Store(true)
	type answer struct {
		status int
		body   string
		took   time.Duration
	}
	run := func(method, path string, out *answer, wg *sync.WaitGroup) {
		defer wg.Done()
		start := time.Now()
		res, err := c.Request(method, path, "")
		if err != nil {
			t.Errorf("%s %s: %v", method, path, err)
			return
		}
		*out = answer{res.Status, res.Body, time.Since(start)}
	}
	var first, wifi, ssids, labels answer
	var wg sync.WaitGroup
	wg.Add(1)
	go run("GET", "/api/devices", &first, &wg)
	<-g.seen // the first read is at the box
	wg.Add(3)
	go run("GET", "/api/wifi/blocked", &wifi, &wg)
	go run("GET", "/api/wifi/ssids", &ssids, &wg)
	go run("GET", "/api/labels", &labels, &wg)
	time.Sleep(50 * time.Millisecond) // all three wait behind it
	wg.Wait()

	if first.status != http.StatusBadGateway || !strings.Contains(first.body, "router unreachable") {
		t.Fatalf("the first read = %d %s, want 502 router unreachable", first.status, first.body)
	}
	hitsAfterFirst := g.hits.Load()
	for name, a := range map[string]answer{"wifi/blocked": wifi, "wifi/ssids": ssids} {
		if a.status != http.StatusBadGateway || !strings.Contains(a.body, "router unreachable") {
			t.Fatalf("%s queued behind = %d %s, want 502 router unreachable", name, a.status, a.body)
		}
		// Each try at the gone box takes 300 ms: waiting behind the first
		// read, these answer with it, not one try later each.
		if a.took > first.took+250*time.Millisecond {
			t.Fatalf("%s queued behind took %v, the first read %v: it tried the box again", name, a.took, first.took)
		}
	}
	if labels.status != http.StatusOK {
		t.Fatalf("the names, queued behind = %d %s, want 200: they do not reach the box", labels.status, labels.body)
	}

	// Asked afterwards, a read tries the box again.
	if status, _ := call(t, c, "GET", "/api/wifi/blocked", ""); status != http.StatusBadGateway {
		t.Fatalf("a later read = %d, want 502", status)
	}
	if g.hits.Load() == hitsAfterFirst {
		t.Fatal("a read asked after the failure did not try the box again")
	}
	g.gone.Store(false)
	if status, body := call(t, c, "GET", "/api/wifi/ssids", ""); status != http.StatusOK {
		t.Fatalf("the box back: %d %s", status, body)
	}
}
