package agent

import (
	"errors"
	"net/http"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// « Retirer ce relais » (#138). The owner's phone signs a bundle without
// this relay, its key listed as revoked, and the hub revokes its token and
// frees its lease. The relay learns it from whichever comes first: the
// bundle it pulls (a hub that dropped the token revocation cannot keep it
// working), or the hub's 410 for its token (the bundle can no longer be
// fetched then). Either way it stops for good: no heartbeat, no long poll,
// nothing on the box, and Run returns ErrRemoved.
//
// A relay the owner has not signed in yet is never listed: it is not
// « removed », it waits. Only a key the bundle revokes, or a relay that was
// listed and is no longer, is.

// errRelayRemoved is the code a removed relay's refusals carry.
var errRelayRemoved = errors.New("agent: this relay was removed from the household")

// isRemoved reports the hub's 410 for this relay's token. Any other refusal
// (401 included, which a hub with a failing database also answers) is
// treated as the hub being unavailable.
func isRemoved(err error) bool {
	var hs *hubStatusError
	return errors.As(err, &hs) && hs.Code == http.StatusGone
}

// listed reports whether b signs this relay in with its own key.
func (a *Agent) listed(b *trust.Bundle) bool {
	return b != nil && listsUs(b, a.state)
}

// revokedIn reports whether b revokes this relay's own key.
func (a *Agent) revokedIn(b *trust.Bundle) bool {
	if b == nil || a.state.identity == nil {
		return false
	}
	id := a.state.identity.KeyID()
	for _, k := range b.Revoked {
		if k == id {
			return true
		}
	}
	return false
}

// markRemoved stops the relay, once.
func (a *Agent) markRemoved(why string) {
	if !a.removed {
		a.log.Warnf("agent: %s: stopping", why)
	}
	a.removed = true
	a.active, a.leaseUntil = false, time.Time{}
	a.status.set(Status{State: StatusRemoved, Reason: why, At: a.now()})
}
