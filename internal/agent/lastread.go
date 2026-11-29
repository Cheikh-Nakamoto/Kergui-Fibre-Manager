package agent

import (
	"net/http"
	"sync"
	"time"
)

// lastRead is what the relay last read of the box on one route of its
// allow-list, and when (#144). A paused relay answers the owner's read from
// it instead of taking the box back from the owner at home.
type lastRead struct {
	body []byte
	at   time.Time
}

// readCache keeps one lastRead per allowed read: the device list, the Wi-Fi
// networks, the reserved Wi-Fi, the Wi-Fi deny list, the filter, the usage.
// Every successful read fills it, the relay's own rounds (its snapshots, the
// reserved Wi-Fi's state) as well as the household's commands, so it is as
// fresh as the state the relay pushes to the hub. Memory only: a relay that
// restarts has none until it reads again.
type readCache struct {
	mu   sync.Mutex
	last map[string]lastRead
}

// remember keeps a read the box answered 200, under the allow-list route it
// matches; any other path (the observations, the labels) is not kept, since
// no command may ask for it.
func (c *readCache) remember(target string, body []byte, at time.Time) {
	rt, _, err := matchRoute(http.MethodGet, target)
	if err != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last == nil {
		c.last = map[string]lastRead{}
	}
	c.last[rt.pattern] = lastRead{body: append([]byte(nil), body...), at: at}
}

// recall returns the last read of an allow-list route.
func (c *readCache) recall(pattern string) (lastRead, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.last[pattern]
	return r, ok
}
