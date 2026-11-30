package domain

import (
	"errors"
	"testing"
	"time"
)

// TestDefaultCatalogue is the RFC-006 price list, in whole francs CFA: what
// the hub's migration writes, and so what is sold until someone edits it
// from the back-office (issue #162).
func TestDefaultCatalogue(t *testing.T) {
	c := DefaultCatalogue()
	for _, tc := range []struct {
		tier  Tier
		term  Term
		code  string
		days  int
		price int64
	}{
		{TierBasic, Term1Month, "basic_1m", 30, 650},
		{TierBasic, Term3Months, "basic_3m", 90, 1850},
		{TierBasic, Term12Months, "basic_12m", 365, 6500},
		{TierMax, Term1Month, "max_1m", 30, 2000},
		{TierMax, Term3Months, "max_3m", 90, 5700},
		{TierMax, Term12Months, "max_12m", 365, 20000},
	} {
		p, err := c.Find(tc.tier, tc.term)
		if err != nil {
			t.Errorf("Find(%s, %s) = %v", tc.tier, tc.term, err)
			continue
		}
		if p.Code != tc.code || p.Days != tc.days || p.PriceXOF != tc.price || p.Tier != tc.tier || p.Term != tc.term || !p.OnSale {
			t.Errorf("Find(%s, %s) = %+v", tc.tier, tc.term, p)
		}
		byCode, err := c.ByCode(tc.code)
		if err != nil || byCode != p {
			t.Errorf("ByCode(%q) = %+v, %v; want %+v", tc.code, byCode, err, p)
		}
		tier, term, err := ParsePassCode(tc.code)
		if err != nil || tier != tc.tier || term != tc.term {
			t.Errorf("ParsePassCode(%q) = %s, %s, %v", tc.code, tier, term, err)
		}
		if code, err := PassCodeOf(tc.tier, tc.term); err != nil || code != tc.code {
			t.Errorf("PassCodeOf(%s, %s) = %q, %v", tc.tier, tc.term, code, err)
		}
	}
	if n := len(c); n != 6 {
		t.Errorf("the catalogue has %d passes, want 6", n)
	}
	if err := c.Valid(); err != nil {
		t.Errorf("the default catalogue is not valid: %v", err)
	}
}

func TestDefaultCatalogueIsACopy(t *testing.T) {
	c := DefaultCatalogue()
	c[0].PriceXOF = 1
	if DefaultCatalogue()[0].PriceXOF == 1 {
		t.Error("DefaultCatalogue() hands out the shared list")
	}
}

func TestUnknownPass(t *testing.T) {
	c := DefaultCatalogue()
	for _, tc := range []struct {
		tier Tier
		term Term
	}{
		{TierFree, Term1Month},
		{TierMax, Term("6m")},
		{Tier("gold"), Term1Month},
	} {
		if _, err := c.Find(tc.tier, tc.term); !errors.Is(err, ErrUnknownPass) {
			t.Errorf("Find(%s, %s) = %v, want ErrUnknownPass", tc.tier, tc.term, err)
		}
		if _, err := PassCodeOf(tc.tier, tc.term); !errors.Is(err, ErrUnknownPass) {
			t.Errorf("PassCodeOf(%s, %s) = %v, want ErrUnknownPass", tc.tier, tc.term, err)
		}
	}
	for _, code := range []string{"", "max", "max_6m", "trial", "free_1m", "max_30d"} {
		if _, err := c.ByCode(code); !errors.Is(err, ErrUnknownPass) {
			t.Errorf("ByCode(%q) = %v, want ErrUnknownPass", code, err)
		}
		if _, _, err := ParsePassCode(code); !errors.Is(err, ErrUnknownPass) {
			t.Errorf("ParsePassCode(%q) = %v, want ErrUnknownPass", code, err)
		}
	}
}

// TestTrialPassNotForSale: the trial is a grant, never something a checkout
// can be opened for.
func TestTrialPassNotForSale(t *testing.T) {
	if TrialPass.Tier != TierMax || TrialPass.Days != 7 || TrialPass.PriceXOF != 0 || TrialPass.OnSale {
		t.Errorf("TrialPass = %+v", TrialPass)
	}
	if _, err := DefaultCatalogue().ByCode(TrialPass.Code); !errors.Is(err, ErrUnknownPass) {
		t.Errorf("the trial can be looked up as a product: %v", err)
	}
}

// TestCatalogueOnSale: a pass taken off sale is no longer offered, but it
// stays in the catalogue, readable by its code, so the payments and the
// subscriptions already recorded with it keep their meaning.
func TestCatalogueOnSale(t *testing.T) {
	c, err := DefaultCatalogue().Edit("max_3m", PassEdit{PriceXOF: 5700, Days: 90, OnSale: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.OnSale() {
		if p.Code == "max_3m" {
			t.Fatal("a pass off sale is offered")
		}
	}
	if n := len(c.OnSale()); n != 5 {
		t.Errorf("%d passes on sale, want 5", n)
	}
	if p, err := c.ByCode("max_3m"); err != nil || p.OnSale {
		t.Errorf("ByCode(off sale) = %+v, %v", p, err)
	}
}

// TestCatalogueEdit: the price, the days and « en vente » change; the
// code, the tier and the term never do.
func TestCatalogueEdit(t *testing.T) {
	before := DefaultCatalogue()
	after, err := before.Edit("max_1m", PassEdit{PriceXOF: 100, Days: 31, OnSale: true})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := after.ByCode("max_1m")
	if p.PriceXOF != 100 || p.Days != 31 || !p.OnSale || p.Tier != TierMax || p.Term != Term1Month {
		t.Errorf("edited pass = %+v", p)
	}
	if old, _ := before.ByCode("max_1m"); old.PriceXOF != 2000 {
		t.Errorf("Edit changed the catalogue it was called on: %+v", old)
	}
	if _, err := before.Edit("max_6m", PassEdit{PriceXOF: 1000, Days: 30, OnSale: true}); !errors.Is(err, ErrUnknownPass) {
		t.Errorf("Edit(unknown) = %v", err)
	}
}

// TestCatalogueEditBounds: a price of 100 to 1 000 000 F, 1 to 730 days.
func TestCatalogueEditBounds(t *testing.T) {
	c := DefaultCatalogue()
	for _, tc := range []struct {
		edit PassEdit
		want error
	}{
		{PassEdit{PriceXOF: 100, Days: 1, OnSale: true}, nil},
		{PassEdit{PriceXOF: 1_000_000, Days: 730, OnSale: true}, nil},
		{PassEdit{PriceXOF: 99, Days: 30, OnSale: true}, ErrPassPrice},
		{PassEdit{PriceXOF: 0, Days: 30, OnSale: true}, ErrPassPrice},
		{PassEdit{PriceXOF: -650, Days: 30, OnSale: true}, ErrPassPrice},
		{PassEdit{PriceXOF: 1_000_001, Days: 30, OnSale: true}, ErrPassPrice},
		{PassEdit{PriceXOF: 650, Days: 0, OnSale: true}, ErrPassDays},
		{PassEdit{PriceXOF: 650, Days: -1, OnSale: true}, ErrPassDays},
		{PassEdit{PriceXOF: 650, Days: 731, OnSale: true}, ErrPassDays},
	} {
		if _, err := c.Edit("basic_1m", tc.edit); !errors.Is(err, tc.want) {
			t.Errorf("Edit(%+v) = %v, want %v", tc.edit, err, tc.want)
		}
	}
}

// TestCatalogueEditKeepsATierOnSale: the last pass on sale of a tier cannot
// be taken off sale; the purchase page would have nothing to offer for it.
func TestCatalogueEditKeepsATierOnSale(t *testing.T) {
	c := DefaultCatalogue()
	var err error
	for _, code := range []string{"basic_3m", "basic_12m"} {
		if c, err = c.Edit(code, PassEdit{PriceXOF: 1850, Days: 90, OnSale: false}); err != nil {
			t.Fatalf("%s off sale: %v", code, err)
		}
	}
	if _, err := c.Edit("basic_1m", PassEdit{PriceXOF: 650, Days: 30, OnSale: false}); !errors.Is(err, ErrLastOnSale) {
		t.Errorf("last Basic off sale = %v, want ErrLastOnSale", err)
	}
	// Max still has three: one can go.
	if _, err := c.Edit("max_1m", PassEdit{PriceXOF: 2000, Days: 30, OnSale: false}); err != nil {
		t.Errorf("one Max off sale = %v", err)
	}
	// Back on sale is always fine.
	if _, err := c.Edit("basic_3m", PassEdit{PriceXOF: 1850, Days: 90, OnSale: true}); err != nil {
		t.Errorf("back on sale = %v", err)
	}
}

// TestCatalogueValid: what the store hands back is checked as a whole.
func TestCatalogueValid(t *testing.T) {
	if err := (Catalogue{}).Valid(); err == nil {
		t.Error("an empty catalogue is valid")
	}
	c := DefaultCatalogue()
	c[3].PriceXOF = 0
	if err := c.Valid(); !errors.Is(err, ErrPassPrice) {
		t.Errorf("a pass at 0 F: %v", err)
	}
	c = DefaultCatalogue()
	c = append(c, c[0])
	if err := c.Valid(); err == nil {
		t.Error("a code twice is valid")
	}
}

// TestCatalogueRate: the Basic → Max ratio is the current monthly prices,
// Basic 1 month over Max 1 month, whether they are on sale or not.
func TestCatalogueRate(t *testing.T) {
	if r := DefaultCatalogue().Rate(); r != (Rate{Basic: 650, Max: 2000}) {
		t.Errorf("default rate = %+v", r)
	}
	c, err := DefaultCatalogue().Edit("max_1m", PassEdit{PriceXOF: 2600, Days: 30, OnSale: false})
	if err != nil {
		t.Fatal(err)
	}
	c, err = c.Edit("basic_1m", PassEdit{PriceXOF: 1300, Days: 30, OnSale: true})
	if err != nil {
		t.Fatal(err)
	}
	r := c.Rate()
	if r != (Rate{Basic: 1300, Max: 2600}) {
		t.Fatalf("rate = %+v", r)
	}
	// Half: 20 Basic days are now 10 Max days.
	if got := ConvertBasicToMax(20*24*time.Hour, r); got != 240*time.Hour {
		t.Errorf("ConvertBasicToMax at 1300/2600 = %v, want 240h", got)
	}
}
