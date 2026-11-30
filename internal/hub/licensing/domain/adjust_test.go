package domain

import (
	"errors"
	"testing"
	"time"
)

// Issue #163: the back-office corrects a running pass (its end, its tier,
// or stops it), and adds no paid time doing so.

func TestAdjust_End(t *testing.T) {
	maxPass := Subscription{Account: "a", BoxID: "BOX1", Tier: TierMax, ExpiresAt: t0.Add(12 * day), Channel: ChannelPrepaid}

	earlier, err := maxPass.Adjust(Adjustment{End: t0.Add(5 * day)}, rate, t0)
	if err != nil || !earlier.ExpiresAt.Equal(t0.Add(5*day)) || earlier.Tier != TierMax || earlier.Channel != ChannelPrepaid {
		t.Fatalf("end moved earlier = %+v, %v", earlier, err)
	}
	later, err := maxPass.Adjust(Adjustment{End: t0.Add(40 * day)}, rate, t0)
	if err != nil || !later.ExpiresAt.Equal(t0.Add(40*day)) || later.Tier != TierMax {
		t.Fatalf("end moved later = %+v, %v", later, err)
	}
	// A date given in another zone is stored in UTC (Dakar's own).
	paris := time.FixedZone("Paris", 3600)
	if got, err := maxPass.Adjust(Adjustment{End: t0.Add(5 * day).In(paris)}, rate, t0); err != nil || got.ExpiresAt.Location() != time.UTC {
		t.Fatalf("end in another zone = %v, %v", got.ExpiresAt, err)
	}

	for name, end := range map[string]time.Time{"now": t0, "past": t0.Add(-time.Hour)} {
		if _, err := maxPass.Adjust(Adjustment{End: end}, rate, t0); !errors.Is(err, ErrEndNotAhead) {
			t.Errorf("end %s: %v, want ErrEndNotAhead", name, err)
		}
	}
	if _, err := maxPass.Adjust(Adjustment{End: t0.Add(MaxAdjustAhead + time.Hour)}, rate, t0); !errors.Is(err, ErrEndTooFar) {
		t.Errorf("end too far: %v, want ErrEndTooFar", err)
	}
	if _, err := maxPass.Adjust(Adjustment{End: maxPass.ExpiresAt}, rate, t0); !errors.Is(err, ErrNoChange) {
		t.Errorf("same end: %v, want ErrNoChange", err)
	}
}

func TestAdjust_Tier(t *testing.T) {
	basic := Subscription{Account: "a", BoxID: "BOX1", Tier: TierBasic, ExpiresAt: t0.Add(20 * day)}
	maxPass := Subscription{Account: "a", BoxID: "BOX1", Tier: TierMax, ExpiresAt: t0.Add(20 * day)}

	// Without conversion the end stays.
	up, err := basic.Adjust(Adjustment{Tier: TierMax}, rate, t0)
	if err != nil || up.Tier != TierMax || !up.ExpiresAt.Equal(basic.ExpiresAt) {
		t.Fatalf("Basic → Max = %+v, %v", up, err)
	}
	down, err := maxPass.Adjust(Adjustment{Tier: TierBasic}, rate, t0)
	if err != nil || down.Tier != TierBasic || !down.ExpiresAt.Equal(maxPass.ExpiresAt) {
		t.Fatalf("Max → Basic = %+v, %v", down, err)
	}

	// With it, the time left is converted at the catalogue's ratio, as a
	// Max pass bought over a Basic one: 20 Basic days are 6.5 Max days.
	up, err = basic.Adjust(Adjustment{Tier: TierMax, Convert: true}, rate, t0)
	if want := t0.Add(ConvertBasicToMax(20*day, rate)); err != nil || up.Tier != TierMax || !up.ExpiresAt.Equal(want) {
		t.Fatalf("Basic → Max converted = %+v, %v, want until %v", up, err, want)
	}
	if !up.ExpiresAt.Equal(t0.Add(156 * time.Hour)) {
		t.Fatalf("20 Basic days = %v of Max, want 156 h", up.ExpiresAt.Sub(t0))
	}
	// The other way, 20 Max days are 61.5 Basic days, down to the hour.
	down, err = maxPass.Adjust(Adjustment{Tier: TierBasic, Convert: true}, rate, t0)
	if want := t0.Add(ConvertMaxToBasic(20*day, rate)); err != nil || down.Tier != TierBasic || !down.ExpiresAt.Equal(want) {
		t.Fatalf("Max → Basic converted = %+v, %v, want until %v", down, err, want)
	}
	if got := down.ExpiresAt.Sub(t0); got != 1476*time.Hour {
		t.Fatalf("20 Max days = %v of Basic, want 1476 h", got)
	}
	// The ratio follows the catalogue's prices.
	cheap := Rate{Basic: 1000, Max: 2000}
	if up, _ := basic.Adjust(Adjustment{Tier: TierMax, Convert: true}, cheap, t0); !up.ExpiresAt.Equal(t0.Add(10 * day)) {
		t.Fatalf("at 1000/2000 = %v, want 10 days", up.ExpiresAt.Sub(t0))
	}

	if _, err := basic.Adjust(Adjustment{Tier: TierBasic}, rate, t0); !errors.Is(err, ErrNoChange) {
		t.Errorf("same tier: %v, want ErrNoChange", err)
	}
	if _, err := basic.Adjust(Adjustment{Tier: TierFree}, rate, t0); !errors.Is(err, ErrUnknownPass) {
		t.Errorf("to Free: %v, want ErrUnknownPass (stop the pass instead)", err)
	}
	if _, err := basic.Adjust(Adjustment{Tier: TierMax, Convert: true}, Rate{}, t0); !errors.Is(err, ErrRate) {
		t.Errorf("no ratio: %v, want ErrRate", err)
	}
	// Two hours of Basic are 39 minutes of Max: nothing once rounded down.
	short := Subscription{Tier: TierBasic, ExpiresAt: t0.Add(2 * time.Hour)}
	if _, err := short.Adjust(Adjustment{Tier: TierMax, Convert: true}, rate, t0); !errors.Is(err, ErrTooLittleToConvert) {
		t.Errorf("too little to convert: %v, want ErrTooLittleToConvert", err)
	}
	if _, err := basic.Adjust(Adjustment{Convert: true}, rate, t0); !errors.Is(err, ErrAdjustment) {
		t.Errorf("convert alone: %v, want ErrAdjustment", err)
	}
}

func TestAdjust_Stop(t *testing.T) {
	maxPass := Subscription{Account: "a", BoxID: "BOX1", Tier: TierMax, ExpiresAt: t0.Add(12 * day)}
	stopped, err := maxPass.Adjust(Adjustment{Stop: true}, rate, t0)
	if err != nil || stopped.Active(t0) || stopped.EffectiveTier(t0) != TierFree || !stopped.ExpiresAt.Equal(t0) {
		t.Fatalf("stopped = %+v, %v", stopped, err)
	}
	// The tier stays the one that last ran, as for any pass that ended.
	if stopped.Tier != TierMax {
		t.Fatalf("stopped tier = %v", stopped.Tier)
	}
	if _, err := IssueClaims(stopped, t0); !errors.Is(err, ErrNoActivePass) {
		t.Fatalf("a token after the stop: %v", err)
	}
}

func TestAdjust_Refused(t *testing.T) {
	running := Subscription{Account: "a", BoxID: "BOX1", Tier: TierMax, ExpiresAt: t0.Add(12 * day)}
	life, err := running.GrantLifetime(TierMax)
	if err != nil {
		t.Fatal(err)
	}
	ended := Subscription{Tier: TierMax, ExpiresAt: t0.Add(-day)}
	free := Subscription{Tier: TierFree}
	play := running
	play.Channel = ChannelPlay

	all := []Adjustment{{End: t0.Add(5 * day)}, {Tier: TierBasic}, {Tier: TierBasic, Convert: true}, {Stop: true}}
	for _, a := range all {
		if _, err := life.Adjust(a, rate, t0); !errors.Is(err, ErrLifetimePass) {
			t.Errorf("%+v on a lifetime pass: %v, want ErrLifetimePass (it has its own gesture)", a, err)
		}
		if _, err := ended.Adjust(a, rate, t0); !errors.Is(err, ErrNoActivePass) {
			t.Errorf("%+v on an ended pass: %v, want ErrNoActivePass", a, err)
		}
		if _, err := free.Adjust(a, rate, t0); !errors.Is(err, ErrNoActivePass) {
			t.Errorf("%+v on Free: %v, want ErrNoActivePass", a, err)
		}
		if _, err := play.Adjust(a, rate, t0); !errors.Is(err, ErrPlayPass) {
			t.Errorf("%+v on a Play subscription: %v, want ErrPlayPass", a, err)
		}
	}

	// One correction at a time.
	for _, a := range []Adjustment{
		{},
		{End: t0.Add(5 * day), Tier: TierBasic},
		{End: t0.Add(5 * day), Stop: true},
		{Tier: TierBasic, Stop: true},
		{Stop: true, Convert: true},
	} {
		if _, err := running.Adjust(a, rate, t0); !errors.Is(err, ErrAdjustment) {
			t.Errorf("%+v: %v, want ErrAdjustment", a, err)
		}
	}
}

func TestAdjustment_Kind(t *testing.T) {
	for want, a := range map[string]Adjustment{
		AdjustEnd:  {End: t0},
		AdjustTier: {Tier: TierMax, Convert: true},
		AdjustStop: {Stop: true},
		"":         {End: t0, Stop: true},
	} {
		if got := a.Kind(); got != want {
			t.Errorf("%+v.Kind() = %q, want %q", a, got, want)
		}
	}
}

func TestConvertMaxToBasic_RoundsDownToTheHour(t *testing.T) {
	if got := ConvertMaxToBasic(time.Hour, rate); got != 3*time.Hour {
		t.Fatalf("1 h of Max = %v of Basic, want 3 h (3.08 rounded down)", got)
	}
	if ConvertMaxToBasic(-time.Hour, rate) != 0 || ConvertMaxToBasic(time.Hour, Rate{}) != 0 {
		t.Fatal("nothing to convert gave time")
	}
	// Back and forth never creates time.
	d := 17*day + 5*time.Hour
	if back := ConvertBasicToMax(ConvertMaxToBasic(d, rate), rate); back > d {
		t.Fatalf("Max → Basic → Max = %v, more than %v", back, d)
	}
}
