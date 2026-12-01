package agent

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/trust"
)

// A lot of reads (#152, trust.PathBatch): one signed command for every read
// of a refresh. The relay runs its reads one after the other, on its single
// box session (the in-memory API keeps one, router.SharedGateway), and signs
// one result that carries each answer (trust.Result.Reads). A read of a lot
// is answered exactly as it would be alone: the same allow-list, the same
// guards (the consumption is sampled first), the box taken back for the
// owner (#168), or the « last read » rule while the owner's phone is at home
// (#144). The delegation rules (#47) are a read's: the lot's signature was
// checked as one.

// batchRead is one read of a lot, matched against the allow-list.
type batchRead struct {
	path string
	rt   route
	seg  string
}

// batchReads checks a lot's body: every read a GET of the allow-list, none
// a lot itself. One read that is not refuses the whole lot, before any read
// runs: a lot is never half-run because of what it asked.
func batchReads(body []byte) ([]batchRead, error) {
	paths, err := trust.ParseBatch(body)
	if err != nil {
		return nil, err
	}
	out := make([]batchRead, 0, len(paths))
	for _, p := range paths {
		rt, seg, err := matchRoute(http.MethodGet, p)
		if err != nil {
			return nil, err
		}
		if rt.kind == kindBatch || rt.method != http.MethodGet {
			return nil, fmt.Errorf("%w: %s in a batch", ErrNotAllowed, p)
		}
		out = append(out, batchRead{path: p, rt: rt, seg: seg})
	}
	return out, nil
}

// batch runs a verified lot.
func (a *Agent) batch(ctx context.Context, q *queuedCommand, cmd trust.Command) outcome {
	reads, err := batchReads(q.Body)
	if err != nil {
		a.log.Warnf("agent: refusing a batch: %v", err)
		return answered(http.StatusForbidden, refusalCode(err, "batch_refused"))
	}
	owner := cmd.KeyID == a.verifier.OwnerKeyID()
	if owner && a.yield.readTakesBack() {
		// The owner's lot came through the hub: the owner is away, the box
		// is taken back for the whole lot, and its reads run as anyone's.
		defer a.yield.takeBack("read")()
		owner = false
	}
	if !owner {
		if paused, _ := a.yield.Paused(); paused {
			return answered(http.StatusServiceUnavailable, refusalCode(ErrOwnerAtHome, "owner_at_home"))
		}
	}
	// Each read runs as the command it would have been alone, without the
	// lot's body.
	one := *q
	one.Body = nil
	mark := a.yield.mark()
	out := make([]trust.ReadResult, 0, len(reads))
	for _, r := range reads {
		read := cmd
		read.Path = r.path
		var o outcome
		switch {
		case owner && a.yield.mark() != mark:
			// A read of this lot found the owner on the box: the others
			// do not look again (one look per lot), they are answered
			// from the last read, or owner_at_home.
			o = answered(http.StatusServiceUnavailable, refusalCode(ErrOwnerAtHome, "owner_at_home"))
			if last, ok := a.reads.recall(r.rt.pattern); ok {
				o = fromLastRead(last)
			}
		case owner:
			o = a.ownerRead(ctx, &one, read, r.rt, r.seg)
		default:
			if paused, _ := a.yield.Paused(); paused {
				// The owner came home during the lot.
				o = answered(http.StatusServiceUnavailable, refusalCode(ErrOwnerAtHome, "owner_at_home"))
				break
			}
			o = answered(a.onBox(ctx, &one, read, r.rt, r.seg))
		}
		rr := trust.ReadResult{Path: r.path, Status: o.status, Body: o.body}
		if !o.asOf.IsZero() {
			rr.ServedFrom, rr.AsOf = trust.ServedFromSnapshot, o.asOf
		}
		out = append(out, rr)
	}
	return outcome{status: http.StatusOK, reads: out}
}
