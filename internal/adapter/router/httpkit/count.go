package httpkit

import (
	"context"
	"sync/atomic"
)

// RequestCount counts the HTTP requests sent to a box with a context (#154):
// what one API call, or one screen's refresh, costs the box. The journal
// shows it beside each call.
type RequestCount struct {
	n      atomic.Int64
	parent *RequestCount
}

type countKey struct{}

// CountRequests returns a context under which every request a Session or
// Probe sends adds one to the count returned, and to any count ctx already
// carries: an API call counted inside a refresh counts in both.
func CountRequests(ctx context.Context) (context.Context, *RequestCount) {
	parent, _ := ctx.Value(countKey{}).(*RequestCount)
	c := &RequestCount{parent: parent}
	return context.WithValue(ctx, countKey{}, c), c
}

// N is how many requests were counted; 0 for a nil count.
func (c *RequestCount) N() int64 {
	if c == nil {
		return 0
	}
	return c.n.Load()
}

// counted adds one request to the counts ctx carries.
func counted(ctx context.Context) {
	c, _ := ctx.Value(countKey{}).(*RequestCount)
	for ; c != nil; c = c.parent {
		c.n.Add(1)
	}
}
