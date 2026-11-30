package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/memstore"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

const admin = "6f1c2d3e-0000-4000-8000-000000000001"

const day = 24 * time.Hour

func (f *fixture) edit(t *testing.T, code string, e domain.PassEdit) {
	t.Helper()
	if _, _, err := f.svc.EditPass(context.Background(), code, e, admin); err != nil {
		t.Fatalf("EditPass(%s, %+v) = %v", code, e, err)
	}
}

// TestCatalogue_ReadsTheStore: what the use cases sell is the store's
// catalogue, and a hub without one sells the RFC-006 list.
func TestCatalogue_ReadsTheStore(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	got, err := f.svc.Catalogue(ctx)
	if err != nil || len(got) != 6 {
		t.Fatalf("Catalogue = %+v, %v", got, err)
	}
	for i, p := range domain.DefaultCatalogue() {
		if got[i] != p {
			t.Errorf("pass %d = %+v, want %+v", i, got[i], p)
		}
	}
	bare := &usecase.Service{Store: memstore.New()}
	if c, err := bare.Catalogue(ctx); err != nil || len(c) != 6 || c[3].PriceXOF != 2000 {
		t.Errorf("no store: %+v, %v", c, err)
	}
	if _, _, err := bare.EditPass(ctx, "max_1m", domain.PassEdit{PriceXOF: 100, Days: 30, OnSale: true}, admin); err == nil {
		t.Error("an edit with no store succeeded")
	}
}

// TestEditPass_NewOrdersPayTheNewPriceOpenOnesKeepTheirs is the price lowered
// to 100 F for a test payment (issue #162): the next order costs 100 F, and
// an order opened before is credited with its own days and price.
func TestEditPass_NewOrdersPayTheNewPriceOpenOnesKeepTheirs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	before, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: phone, BoxID: box, PassCode: "max_1m"})
	if err != nil || before.AmountXOF != 2000 {
		t.Fatalf("checkout before: %+v %v", before, err)
	}
	waiting, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: phone, PassCode: "max_1m"})
	if err != nil {
		t.Fatal(err)
	}

	old, now, err := f.svc.EditPass(ctx, "max_1m", domain.PassEdit{PriceXOF: 100, Days: 7, OnSale: true}, admin)
	if err != nil {
		t.Fatal(err)
	}
	if old.PriceXOF != 2000 || old.Days != 30 || now.PriceXOF != 100 || now.Days != 7 {
		t.Fatalf("EditPass = %+v → %+v", old, now)
	}
	// No wait: the edit clears the cache.
	after, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: phone, BoxID: box2, PassCode: "max_1m"})
	if err != nil || after.AmountXOF != 100 || after.Pass.Days != 7 {
		t.Fatalf("checkout after: %+v %v", after, err)
	}
	if req := f.gw.requests[len(f.gw.requests)-1]; req.AmountXOF != 100 {
		t.Fatalf("NabooPay asked for %d F", req.AmountXOF)
	}

	// The order opened at 2 000 F for 30 days is paid after the change: 30 days.
	f.gw.pay(before.OrderID)
	if ok, err := f.svc.SettleOrder(ctx, before.OrderID); !ok || err != nil {
		t.Fatalf("settle: %v %v", ok, err)
	}
	acc, _ := f.store.AccountByPhone(ctx, phone)
	sub, err := f.store.Subscription(ctx, acc.ID, box)
	if err != nil || !sub.ExpiresAt.Equal(t0.Add(30*day)) {
		t.Fatalf("old order credited %+v %v, want 30 days", sub, err)
	}
	pay, _ := f.store.PaymentByRef(ctx, usecase.ProviderNabooPay, before.OrderID)
	if pay.AmountXOF != 2000 || pay.Days != 30 {
		t.Fatalf("old order's payment %+v", pay)
	}

	// The new one: 7 days at 100 F.
	f.gw.pay(after.OrderID)
	if ok, err := f.svc.SettleOrder(ctx, after.OrderID); !ok || err != nil {
		t.Fatalf("settle: %v %v", ok, err)
	}
	if sub, _ := f.store.Subscription(ctx, acc.ID, box2); !sub.ExpiresAt.Equal(t0.Add(7 * day)) {
		t.Fatalf("new order credited %+v, want 7 days", sub)
	}
	if pay, _ := f.store.PaymentByRef(ctx, usecase.ProviderNabooPay, after.OrderID); pay.AmountXOF != 100 || pay.Days != 7 {
		t.Fatalf("new order's payment %+v", pay)
	}

	// The order with no box waits on the account; bound later, it brings
	// the 30 days it was bought with.
	f.gw.pay(waiting.OrderID)
	if ok, err := f.svc.SettleOrder(ctx, waiting.OrderID); !ok || err != nil {
		t.Fatalf("settle waiting: %v %v", ok, err)
	}
	f.edit(t, "max_1m", domain.PassEdit{PriceXOF: 100, Days: 1, OnSale: true})
	f.advance(day)
	out, err := f.svc.BindBox(ctx, acc.ID, "ZTEG00000003")
	if err != nil || !out.Subscription.ExpiresAt.Equal(f.now.Add(30*day)) {
		t.Fatalf("waiting pass bound %+v %v, want 30 days", out.Subscription, err)
	}
}

// TestEditPass_OffSaleIsRefusedAtCheckoutButAPaidOrderIsCredited: a pass taken
// off sale can no longer be bought; what was paid with it still counts.
func TestEditPass_OffSaleIsRefusedAtCheckoutButAPaidOrderIsCredited(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	open, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: phone, BoxID: box, PassCode: "max_3m"})
	if err != nil {
		t.Fatal(err)
	}
	f.edit(t, "max_3m", domain.PassEdit{PriceXOF: 5700, Days: 90, OnSale: false})
	if _, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: phone, BoxID: box, PassCode: "max_3m"}); !errors.Is(err, domain.ErrNotOnSale) {
		t.Fatalf("checkout off sale = %v, want ErrNotOnSale", err)
	}
	f.gw.pay(open.OrderID)
	if ok, err := f.svc.SettleOrder(ctx, open.OrderID); !ok || err != nil {
		t.Fatalf("settle: %v %v", ok, err)
	}
	acc, _ := f.store.AccountByPhone(ctx, phone)
	if sub, err := f.store.Subscription(ctx, acc.ID, box); err != nil || sub.Tier != domain.TierMax || !sub.ExpiresAt.Equal(t0.Add(90*day)) {
		t.Fatalf("paid off-sale pass %+v %v", sub, err)
	}
	// A credit with no order behind it (a back-office grant) names the
	// code too, and is honoured with the catalogue's days.
	sub, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{
		Account: acc.ID, BoxID: box2, PassCode: "max_3m", Provider: usecase.ProviderSupport, Reference: "gift-1",
	})
	if err != nil || !sub.ExpiresAt.Equal(t0.Add(90*day)) {
		t.Fatalf("support credit of an off-sale pass %+v %v", sub, err)
	}
}

// TestEditPass_ConversionFollowsTheMonthlyPrices: an upgrade converts the
// remaining Basic time at the current Basic 1 month / Max 1 month prices.
func TestEditPass_ConversionFollowsTheMonthlyPrices(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	credit := func(code, ref string) domain.Subscription {
		t.Helper()
		sub, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{
			Account: acc.ID, BoxID: box, PassCode: code, Provider: usecase.ProviderNabooPay, Reference: ref,
		})
		if err != nil {
			t.Fatal(err)
		}
		return sub
	}
	credit("basic_1m", "o-1")
	f.edit(t, "basic_1m", domain.PassEdit{PriceXOF: 1000, Days: 30, OnSale: true})
	// 30 Basic days at 1 000 / 2 000 are 15 Max days, plus the Max month.
	if sub := credit("max_1m", "o-2"); sub.Tier != domain.TierMax || !sub.ExpiresAt.Equal(t0.Add(15*day+30*day)) {
		t.Fatalf("upgrade %+v, want 45 days", sub)
	}
}

// TestEditPass_Refusals: the bounds, an unknown code, and the last pass on
// sale of a tier; nothing is written.
func TestEditPass_Refusals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, tc := range []struct {
		code string
		edit domain.PassEdit
		want error
	}{
		{"max_1m", domain.PassEdit{PriceXOF: 99, Days: 30, OnSale: true}, domain.ErrPassPrice},
		{"max_1m", domain.PassEdit{PriceXOF: 1_000_001, Days: 30, OnSale: true}, domain.ErrPassPrice},
		{"max_1m", domain.PassEdit{PriceXOF: 2000, Days: 0, OnSale: true}, domain.ErrPassDays},
		{"max_1m", domain.PassEdit{PriceXOF: 2000, Days: 731, OnSale: true}, domain.ErrPassDays},
		{"max_6m", domain.PassEdit{PriceXOF: 2000, Days: 30, OnSale: true}, domain.ErrUnknownPass},
	} {
		if _, _, err := f.svc.EditPass(ctx, tc.code, tc.edit, admin); !errors.Is(err, tc.want) {
			t.Errorf("EditPass(%s, %+v) = %v, want %v", tc.code, tc.edit, err, tc.want)
		}
	}
	f.edit(t, "basic_1m", domain.PassEdit{PriceXOF: 650, Days: 30, OnSale: false})
	f.edit(t, "basic_3m", domain.PassEdit{PriceXOF: 1850, Days: 90, OnSale: false})
	if _, _, err := f.svc.EditPass(ctx, "basic_12m", domain.PassEdit{PriceXOF: 6500, Days: 365, OnSale: false}, admin); !errors.Is(err, domain.ErrLastOnSale) {
		t.Errorf("last Basic off sale = %v, want ErrLastOnSale", err)
	}
	c, _ := f.svc.Catalogue(ctx)
	if p, _ := c.ByCode("basic_12m"); !p.OnSale {
		t.Error("the refused edit was written")
	}
	if p, _ := c.ByCode("max_1m"); p.PriceXOF != 2000 || p.Days != 30 {
		t.Errorf("a refused edit was written: %+v", p)
	}
	// Who changed it and when.
	if at, by := f.cat.Updated("basic_3m"); !at.Equal(t0) || by != admin {
		t.Errorf("updated %v by %q", at, by)
	}
}

// TestCatalogue_CacheIsShortAndClearedByAnEdit: an edit made on this hub
// shows at once; one made on another hub instance within CatalogueTTL.
func TestCatalogue_CacheIsShortAndClearedByAnEdit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.Catalogue(ctx); err != nil {
		t.Fatal(err)
	}
	other := &usecase.Service{Store: f.store, CatalogueStore: f.cat, Now: func() time.Time { return f.now }}
	if _, _, err := other.EditPass(ctx, "max_12m", domain.PassEdit{PriceXOF: 15000, Days: 365, OnSale: true}, admin); err != nil {
		t.Fatal(err)
	}
	price := func() int64 {
		c, err := f.svc.Catalogue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		p, _ := c.ByCode("max_12m")
		return p.PriceXOF
	}
	if got := price(); got != 20000 {
		t.Fatalf("within the TTL the cache answers %d, want the cached 20000", got)
	}
	f.advance(usecase.CatalogueTTL)
	if got := price(); got != 15000 {
		t.Fatalf("after the TTL %d, want 15000", got)
	}
}
