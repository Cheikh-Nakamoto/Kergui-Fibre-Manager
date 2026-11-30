package domain

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// Term is how long a pass lasts, as sold.
type Term string

const (
	Term1Month   Term = "1m"
	Term3Months  Term = "3m"
	Term12Months Term = "12m"
)

// Pass is a prepaid product: a tier for a number of days, at a price in
// whole francs CFA (XOF has no minor unit). Mobile money has no reliable
// recurring debit, so there is no renewal: each pass is bought (RFC-006,
// Passes, not recurring billing).
//
// The six passes sold (Basic and Max, for 1, 3 and 12 months) have fixed
// codes, tiers and terms. Their days, price and whether they are on sale
// live in the hub's base and are edited from the back-office (issue #162):
// a Catalogue is that list as read at one moment.
type Pass struct {
	Code     string // product code, e.g. "max_3m"; what a checkout names
	Tier     Tier
	Term     Term
	Days     int
	PriceXOF int64
	// OnSale says a checkout may be opened for the pass. One taken off sale
	// keeps its code and stays in the catalogue: the payments and
	// subscriptions already recorded with it keep their meaning.
	OnSale bool
}

// Duration is how long the pass adds to a subscription.
func (p Pass) Duration() time.Duration { return time.Duration(p.Days) * 24 * time.Hour }

// The bounds of a pass edited from the back-office (issue #162).
const (
	MinPriceXOF = 100
	MaxPriceXOF = 1_000_000
	MinPassDays = 1
	MaxPassDays = 730
)

var (
	// ErrUnknownPass is a product this hub does not sell.
	ErrUnknownPass = errors.New("licensing: unknown pass")
	// ErrNotOnSale is a pass of the catalogue taken off sale: it can no
	// longer be bought, but what was paid with it is still credited.
	ErrNotOnSale = errors.New("licensing: this pass is not on sale")
	// ErrPassPrice and ErrPassDays are an edit outside the bounds.
	ErrPassPrice = errors.New("licensing: a pass costs 100 to 1 000 000 F")
	ErrPassDays  = errors.New("licensing: a pass lasts 1 to 730 days")
	// ErrLastOnSale refuses taking off sale the last pass of a tier: the
	// purchase page would have nothing left to offer for it.
	ErrLastOnSale = errors.New("licensing: at least one pass of each tier stays on sale")
)

// defaultCatalogue is the RFC-006 price list, the one the hub's migration
// writes (0009_catalogue): nothing changes until someone edits it. A month
// is 30 days, as the RFC says. The RFC gives 3 and 12 months no day count:
// 3 months is 3 × 30 = 90 days, and 12 months is a calendar year, 365 days,
// rather than 360 — someone who buys "a year" on 1 March expects it to
// last to the next 1 March, and the five days cost less than the support
// conversation.
var defaultCatalogue = Catalogue{
	{Code: "basic_1m", Tier: TierBasic, Term: Term1Month, Days: 30, PriceXOF: 650, OnSale: true},
	{Code: "basic_3m", Tier: TierBasic, Term: Term3Months, Days: 90, PriceXOF: 1850, OnSale: true},
	{Code: "basic_12m", Tier: TierBasic, Term: Term12Months, Days: 365, PriceXOF: 6500, OnSale: true},
	{Code: "max_1m", Tier: TierMax, Term: Term1Month, Days: 30, PriceXOF: 2000, OnSale: true},
	{Code: "max_3m", Tier: TierMax, Term: Term3Months, Days: 90, PriceXOF: 5700, OnSale: true},
	{Code: "max_12m", Tier: TierMax, Term: Term12Months, Days: 365, PriceXOF: 20000, OnSale: true},
}

// TrialPass is the 7 days of Max a phone number and a box get once. It is
// granted, never sold, so it is not in the catalogue and has no product code
// a checkout could name.
var TrialPass = Pass{Code: "max_trial", Tier: TierMax, Days: 7}

// DefaultCatalogue is the RFC-006 price list: the seed of the hub's base,
// and the catalogue of a hub (or a test) with no base. The slice is the
// caller's.
func DefaultCatalogue() Catalogue { return append(Catalogue(nil), defaultCatalogue...) }

// ParsePassCode is the tier and term a catalogue code names. Codes, tiers
// and terms never change, so this needs no catalogue.
func ParsePassCode(code string) (Tier, Term, error) {
	for _, p := range defaultCatalogue {
		if p.Code == code {
			return p.Tier, p.Term, nil
		}
	}
	return "", "", ErrUnknownPass
}

// PassCodeOf is the catalogue code of a tier for a term.
func PassCodeOf(tier Tier, term Term) (string, error) {
	for _, p := range defaultCatalogue {
		if p.Tier == tier && p.Term == term {
			return p.Code, nil
		}
	}
	return "", ErrUnknownPass
}

// Catalogue is the passes sold, in the order the pages list them: all six,
// on sale or not.
type Catalogue []Pass

// ByCode is the pass a product code names, on sale or not.
func (c Catalogue) ByCode(code string) (Pass, error) {
	for _, p := range c {
		if p.Code == code {
			return p, nil
		}
	}
	return Pass{}, ErrUnknownPass
}

// Find is the pass of a tier for a term, on sale or not.
func (c Catalogue) Find(tier Tier, term Term) (Pass, error) {
	for _, p := range c {
		if p.Tier == tier && p.Term == term {
			return p, nil
		}
	}
	return Pass{}, ErrUnknownPass
}

// OnSale lists the passes a checkout may be opened for.
func (c Catalogue) OnSale() Catalogue {
	out := Catalogue{}
	for _, p := range c {
		if p.OnSale {
			out = append(out, p)
		}
	}
	return out
}

// Rate is the pro-rata between Basic and Max time: the current monthly
// prices, Basic 1 month and Max 1 month, on sale or not (RFC-006, Upgrade).
func (c Catalogue) Rate() Rate {
	var r Rate
	if p, err := c.Find(TierBasic, Term1Month); err == nil {
		r.Basic = p.PriceXOF
	}
	if p, err := c.Find(TierMax, Term1Month); err == nil {
		r.Max = p.PriceXOF
	}
	return r
}

// PassEdit is what the back-office changes on a pass.
type PassEdit struct {
	PriceXOF int64
	Days     int
	OnSale   bool
}

// Edit is the catalogue with the pass of code changed as e says, if the
// result is valid. The catalogue it is called on is not changed.
func (c Catalogue) Edit(code string, e PassEdit) (Catalogue, error) {
	i := slices.IndexFunc(c, func(p Pass) bool { return p.Code == code })
	if i < 0 {
		return nil, ErrUnknownPass
	}
	out := slices.Clone(c)
	out[i].PriceXOF, out[i].Days, out[i].OnSale = e.PriceXOF, e.Days, e.OnSale
	if err := out.Valid(); err != nil {
		return nil, err
	}
	return out, nil
}

// Valid checks the catalogue as a whole: the six codes once each, with
// their own tier and term, prices and days within the bounds, and at least
// one pass of each tier on sale.
func (c Catalogue) Valid() error {
	if len(c) != len(defaultCatalogue) {
		return fmt.Errorf("licensing: the catalogue has %d passes, want %d", len(c), len(defaultCatalogue))
	}
	seen := map[string]bool{}
	onSale := map[Tier]bool{}
	for _, p := range c {
		tier, term, err := ParsePassCode(p.Code)
		if err != nil || seen[p.Code] || tier != p.Tier || term != p.Term {
			return fmt.Errorf("licensing: catalogue pass %q: %w", p.Code, ErrUnknownPass)
		}
		seen[p.Code] = true
		if p.PriceXOF < MinPriceXOF || p.PriceXOF > MaxPriceXOF {
			return fmt.Errorf("%w (%s: %d F)", ErrPassPrice, p.Code, p.PriceXOF)
		}
		if p.Days < MinPassDays || p.Days > MaxPassDays {
			return fmt.Errorf("%w (%s: %d days)", ErrPassDays, p.Code, p.Days)
		}
		if p.OnSale {
			onSale[p.Tier] = true
		}
	}
	if !onSale[TierBasic] || !onSale[TierMax] {
		return ErrLastOnSale
	}
	return nil
}
