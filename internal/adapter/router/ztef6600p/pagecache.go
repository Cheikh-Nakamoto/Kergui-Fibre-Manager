package ztef6600p

import (
	"context"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// pageCache keeps the data pages read from the box a few seconds
// (port.RouterOptions.PageCache, #154). One read of the box costs 1.5 to
// 3.5 s at home, and a screen's reads go through the same pages again: the
// Wi-Fi lock and the Wi-Fi deny list both read the rule table, the device
// list and the blocked list both read the firewall's, and the watch service
// reads them in the same seconds as the open app.
//
// What it keeps is the box's own answer, page by page (the data tag), never
// what kergui made of it: the names, approvals and notes the core adds come
// from its database every time.
//
// It is never stale after a write: every write through the gateway reads the
// box itself from its start and drops every page at its end, whatever it
// touched, and so does a login (another client may have changed the box
// while the session was lost). ForgetPages drops them for a change the
// gateway did not see.
//
// Within one pass over the box (port.OnePass, GET /api/home) a page read
// during the pass is used until its end, however long the box takes: one
// read of each page for a whole screen.
//
// It also remembers the view (menuView) loaded last: a data page of that
// view, read a moment later, does not load it again, as readACL always read
// two pages after one view. Any other view in between, a login, or a write,
// and the view is loaded as before.
//
// With a zero ttl it keeps nothing and every read goes to the box, as before.
type pageCache struct {
	ttl time.Duration
	now func() time.Time

	mu     sync.Mutex
	pages  map[string]cachedPage
	writes int // > 0 while a write runs: every read goes to the box
	// view is the menuView loaded last, at viewAt; viewToken: by loadView,
	// which took the page token it carries (the SSID page needs it).
	view      string
	viewAt    time.Time
	viewToken bool
}

type cachedPage struct {
	body string
	// token is the page token in force when the page was read: the SSID
	// page's secrets are decrypted with it.
	token string
	at    time.Time
	pass  any // the pass it was read in (port.OnePass), nil outside one
}

func newPageCache(ttl time.Duration, now func() time.Time) *pageCache {
	if now == nil {
		now = time.Now
	}
	return &pageCache{ttl: ttl, now: now, pages: map[string]cachedPage{}}
}

// reading reports whether reads may use the cache: it is on and no write runs.
func (c *pageCache) reading() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ttl > 0 && c.writes == 0
}

// get returns the page read under tag less than ttl ago, or during the
// pass ctx belongs to.
func (c *pageCache) get(ctx context.Context, tag string) (cachedPage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ttl <= 0 || c.writes > 0 {
		return cachedPage{}, false
	}
	p, ok := c.pages[tag]
	if !ok {
		return cachedPage{}, false
	}
	if p.pass != nil && p.pass == port.PassOf(ctx) {
		return p, true
	}
	if c.now().Sub(p.at) >= c.ttl {
		return cachedPage{}, false
	}
	return p, true
}

// put keeps a page just read from the box. Nothing is kept while a write
// runs: the write drops everything at its end anyway.
func (c *pageCache) put(ctx context.Context, tag, body, token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ttl <= 0 || c.writes > 0 {
		return
	}
	c.pages[tag] = cachedPage{body: body, token: token, at: c.now(), pass: port.PassOf(ctx)}
}

// viewed records the view just loaded; withToken: by loadView.
func (c *pageCache) viewed(view string, withToken bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.view, c.viewAt, c.viewToken = view, c.now(), withToken
}

// viewCurrent reports whether view is the one loaded last, under ttl ago,
// outside a write (a write loads its views as it always did); needToken: by
// loadView.
func (c *pageCache) viewCurrent(view string, needToken bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ttl <= 0 || c.writes > 0 || c.view != view || (needToken && !c.viewToken) {
		return false
	}
	return c.now().Sub(c.viewAt) < c.ttl
}

// forget drops every page, the view loaded last kept.
func (c *pageCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.pages)
}

// loggedIn drops every page and the view: a new session starts from nothing.
func (c *pageCache) loggedIn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.pages)
	c.view, c.viewToken = "", false
}

// write starts a write: until the function it returns runs, every read goes
// to the box and nothing is kept; at both ends every page is dropped.
// Usage: defer g.cache.write()().
func (c *pageCache) write() func() {
	c.mu.Lock()
	c.writes++
	clear(c.pages)
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.writes--
		clear(c.pages)
		c.mu.Unlock()
	}
}

// ForgetPages implements port.PageForgetter: the next read of every page
// goes to the box.
func (g *Gateway) ForgetPages() { g.cache.forget() }
