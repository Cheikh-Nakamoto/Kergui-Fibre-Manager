package domain

import (
	"errors"
	"time"
)

// A correction (issue #163) is the back-office setting a running pass right:
// a mistyped renewal, a pass given on the wrong tier, a refund. It moves the
// end, changes the tier, or stops the pass now. Unlike a renewal (#98) or an
// extension (#78) it says what the pass should have been, not that time was
// paid or given: no payment is written, and the renewal ledger does not
// count it (the store saves it with SaveCorrection). A lifetime pass is not
// corrected: it has its own « Retirer ». A Google Play subscription is not
// either: Play is the authority on it (ApplyPlay), and its next notification
// would overwrite the correction.

var (
	// ErrAdjustment is a correction that is not exactly one of a new end, a
	// new tier (converted or not) or a stop.
	ErrAdjustment = errors.New("licensing: a correction is one of a new end, a new tier or a stop")
	// ErrEndNotAhead is a new end at or before now: stop the pass instead.
	ErrEndNotAhead = errors.New("licensing: the new end is not in the future; stop the pass instead")
	// ErrEndTooFar is a new end more than MaxAdjustAhead away: a typo.
	ErrEndTooFar = errors.New("licensing: the new end is more than 5 years ahead")
	// ErrNoChange is a correction that leaves the pass as it is.
	ErrNoChange = errors.New("licensing: the correction changes nothing")
	// ErrPlayPass refuses correcting a Google Play subscription.
	ErrPlayPass = errors.New("licensing: a Google Play subscription follows Play; correct it in the Play Console")
	// ErrTooLittleToConvert is a conversion that leaves less than an hour.
	ErrTooLittleToConvert = errors.New("licensing: less than an hour left once converted; change the tier without converting, or stop the pass")
)

// MaxAdjustAhead bounds a corrected end: five years, past any pass sold.
const MaxAdjustAhead = 5 * 365 * 24 * time.Hour

// The kinds of correction, as the action log records them.
const (
	AdjustEnd  = "end"
	AdjustTier = "tier"
	AdjustStop = "stop"
)

// Adjustment is one correction: exactly one of End, Tier (with Convert or
// not) and Stop.
type Adjustment struct {
	// End is the pass's new end, ahead of now.
	End time.Time
	// Tier is the pass's new tier, Basic or Max. The end stays, unless
	// Convert: then the time left is converted at the catalogue's ratio, as
	// a Max pass bought over a Basic one (ConvertBasicToMax), or the other
	// way round (ConvertMaxToBasic).
	Tier    Tier
	Convert bool
	// Stop ends the pass now: the box is Free.
	Stop bool
}

// Kind is the correction's kind (AdjustEnd, AdjustTier, AdjustStop), empty
// when it is not exactly one.
func (a Adjustment) Kind() string {
	n, kind := 0, ""
	if !a.End.IsZero() {
		n, kind = n+1, AdjustEnd
	}
	if a.Tier != "" {
		n, kind = n+1, AdjustTier
	}
	if a.Stop {
		n, kind = n+1, AdjustStop
	}
	if n != 1 || (a.Convert && kind != AdjustTier) {
		return ""
	}
	return kind
}

// ConvertMaxToBasic turns remaining Max time into Basic time at the rate r,
// ConvertBasicToMax's inverse, rounded down to the whole hour as well.
func ConvertMaxToBasic(d time.Duration, r Rate) time.Duration {
	if d <= 0 || !r.valid() {
		return 0
	}
	secs := int64(d/time.Second) * r.Max / r.Basic
	return (time.Duration(secs) * time.Second).Truncate(time.Hour)
}

// Adjust corrects the running pass (see Adjustment). The tier of a stopped
// pass stays the one that last ran, as for any pass that ended.
func (s Subscription) Adjust(a Adjustment, r Rate, now time.Time) (Subscription, error) {
	kind := a.Kind()
	switch {
	case kind == "":
		return s, ErrAdjustment
	case kind == AdjustTier && a.Tier != TierBasic && a.Tier != TierMax:
		return s, ErrUnknownPass
	case s.Lifetime:
		return s, ErrLifetimePass
	case s.Channel == ChannelPlay:
		return s, ErrPlayPass
	case !s.Active(now):
		return s, ErrNoActivePass
	}
	switch kind {
	case AdjustEnd:
		end := a.End.UTC()
		switch {
		case !end.After(now):
			return s, ErrEndNotAhead
		case end.Sub(now) > MaxAdjustAhead:
			return s, ErrEndTooFar
		case end.Equal(s.ExpiresAt):
			return s, ErrNoChange
		}
		s.ExpiresAt = end
	case AdjustTier:
		if a.Tier == s.Tier {
			return s, ErrNoChange
		}
		if a.Convert {
			if !r.valid() {
				return s, ErrRate
			}
			left := s.ExpiresAt.Sub(now)
			d := ConvertBasicToMax(left, r)
			if a.Tier == TierBasic {
				d = ConvertMaxToBasic(left, r)
			}
			if d <= 0 {
				return s, ErrTooLittleToConvert
			}
			s.ExpiresAt = now.Add(d)
		}
		s.Tier = a.Tier
	case AdjustStop:
		s.ExpiresAt = now
	}
	return s, nil
}
