package usecase_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

func TestFindAccount_ByTheNumberTypedAnyWay(t *testing.T) {
	f := newFixture(t)
	acc := f.signIn(t)
	for _, raw := range []string{"771234567", "77 123 45 67", "+221771234567", "00221771234567", "+221 77-123-45-67"} {
		got, err := f.svc.FindAccount(context.Background(), raw)
		if err != nil || got.ID != acc.ID {
			t.Fatalf("FindAccount(%q) = %+v %v", raw, got, err)
		}
	}
	if _, err := f.svc.FindAccount(context.Background(), "781234567"); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("an unknown number: %v", err)
	}
	if _, err := f.svc.FindAccount(context.Background(), "pas un numéro"); err == nil {
		t.Fatal("a bad number was accepted")
	}
	// Looking someone up sends them nothing: no sign-in code from support.
	if n := f.sender.count(phone); n != 1 {
		t.Fatalf("%d messages to the number, want only its own sign-in code", n)
	}
}

func TestExtendPass_MovesTheEndDate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "max_1m", Provider: usecase.ProviderNabooPay, Reference: "r1"}); err != nil {
		t.Fatal(err)
	}
	before, _ := f.store.Subscription(ctx, acc.ID, box)
	sub, err := f.svc.ExtendPass(ctx, acc.ID, "zteg00000001", 5)
	if err != nil || !sub.ExpiresAt.Equal(before.ExpiresAt.AddDate(0, 0, 5)) || sub.Tier != domain.TierMax {
		t.Fatalf("extend = %+v %v (was %v)", sub, err, before.ExpiresAt)
	}
	if stored, _ := f.store.Subscription(ctx, acc.ID, box); !stored.ExpiresAt.Equal(sub.ExpiresAt) {
		t.Fatalf("stored %v, want %v", stored.ExpiresAt, sub.ExpiresAt)
	}
	if _, err := f.svc.ExtendPass(ctx, acc.ID, box2, 5); !errors.Is(err, domain.ErrNoActivePass) {
		t.Fatalf("a box without a pass: %v", err)
	}
	if _, err := f.svc.ExtendPass(ctx, acc.ID, box, 366); !errors.Is(err, domain.ErrExtendDays) {
		t.Fatalf("366 days: %v", err)
	}
}

func TestAdminTransfer_PastTheCustomerLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "max_3m", Provider: usecase.ProviderNabooPay, Reference: "r1"}); err != nil {
		t.Fatal(err)
	}
	for _, mv := range [][2]string{{box, box2}, {box2, box}} {
		if _, err := f.svc.Transfer(ctx, acc.ID, mv[0], mv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.Transfer(ctx, acc.ID, box, box2); !errors.Is(err, domain.ErrTransferLimit) {
		t.Fatalf("the customer's third transfer: %v", err)
	}
	before, _ := f.store.Subscription(ctx, acc.ID, box)
	sub, err := f.svc.AdminTransfer(ctx, acc.ID, box, box2)
	if err != nil || sub.BoxID != box2 || !sub.ExpiresAt.Equal(before.ExpiresAt) {
		t.Fatalf("admin transfer = %+v %v", sub, err)
	}
	// It does not use up the customer's own transfers.
	if n := len(f.store.Transfers()); n != 2 {
		t.Fatalf("%d transfers counted against the customer, want 2", n)
	}
	// The other rules hold: nothing to move, the same box.
	if _, err := f.svc.AdminTransfer(ctx, acc.ID, box, box2); !errors.Is(err, domain.ErrNoActivePass) {
		t.Fatalf("nothing on the old box: %v", err)
	}
	if _, err := f.svc.AdminTransfer(ctx, acc.ID, box2, box2); !errors.Is(err, domain.ErrSameBox) {
		t.Fatalf("same box: %v", err)
	}
}

func TestRevokeSessions_SignsEveryPhoneOutOfTheAppAndTheHub(t *testing.T) {
	f := newFixture(t)
	id := &fakeIdentity{}
	f.svc.Identity = id
	ctx := context.Background()
	var tokens []string
	for i, device := range []string{"Pixel", "Tecno"} {
		if i > 0 {
			f.advance(2 * time.Minute)
		}
		if _, err := f.svc.RequestOTP(ctx, phone); err != nil {
			t.Fatal(err)
		}
		in, err := f.svc.VerifyOTP(ctx, phone, f.sender.code(t), device)
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, in.Token)
	}
	acc, _ := f.svc.Authenticate(ctx, tokens[0])
	n, err := f.svc.RevokeSessions(ctx, acc.ID)
	if err != nil || n != 2 {
		t.Fatalf("RevokeSessions = %d %v, want 2", n, err)
	}
	for _, tok := range tokens {
		if _, err := f.svc.Authenticate(ctx, tok); !errors.Is(err, usecase.ErrUnauthenticated) {
			t.Fatalf("a revoked session still authenticates: %v", err)
		}
	}
	if len(id.signedOut) != 1 || id.signedOut[0].ID != acc.ID {
		t.Fatalf("hub sign-outs = %v", id.signedOut)
	}
	if n, err := f.svc.RevokeSessions(ctx, acc.ID); err != nil || n != 0 {
		t.Fatalf("again = %d %v", n, err)
	}
	if _, err := f.svc.RevokeSessions(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("an unknown account: %v", err)
	}
}

// TestRenewPass is the household page's « Renouveler » (issue #98): any
// tier and days, from the current end, recorded as money received by hand
// (counted in the revenue) or as a gift at 0 F.
func TestRenewPass(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "max_1m", Provider: usecase.ProviderNabooPay, Reference: "r1"}); err != nil {
		t.Fatal(err)
	}
	before, _ := f.store.Subscription(ctx, acc.ID, box)
	sub, err := f.svc.RenewPass(ctx, usecase.RenewInput{Account: acc.ID, BoxID: box, Tier: domain.TierMax, Days: 30, AmountXOF: 2000, Reference: "m1"})
	if err != nil || !sub.ExpiresAt.Equal(before.ExpiresAt.Add(30*24*time.Hour)) {
		t.Fatalf("renew = %+v %v (was %v)", sub, err, before.ExpiresAt)
	}
	pay, err := f.store.PaymentByRef(ctx, usecase.ProviderManual, "m1")
	if err != nil || pay.AmountXOF != 2000 || pay.PassCode != "max_30d" || pay.Status != usecase.PaymentCredited {
		t.Fatalf("manual payment = %+v %v", pay, err)
	}
	// A gift: recorded at 0 F under support, as the « Geste commercial ».
	if _, err := f.svc.RenewPass(ctx, usecase.RenewInput{Account: acc.ID, BoxID: box2, Tier: domain.TierBasic, Days: 10, Reference: "g1"}); err != nil {
		t.Fatal(err)
	}
	if pay, err := f.store.PaymentByRef(ctx, usecase.ProviderSupport, "g1"); err != nil || pay.AmountXOF != 0 || pay.PassCode != "basic_10d" {
		t.Fatalf("gift payment = %+v %v", pay, err)
	}
	if _, err := f.svc.RenewPass(ctx, usecase.RenewInput{Account: acc.ID, BoxID: box, Tier: domain.TierMax, Days: 0, Reference: "x"}); !errors.Is(err, domain.ErrManualPass) {
		t.Fatalf("0 days: %v", err)
	}
	// A manual code is no product a checkout sells.
	if _, err := f.svc.Checkout(ctx, usecase.CheckoutInput{Phone: string(acc.Phone), BoxID: box, PassCode: "max_30d"}); !errors.Is(err, domain.ErrUnknownPass) {
		t.Fatalf("checkout of a manual pass: %v", err)
	}
	// Nor can a NabooPay credit name one.
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "max_30d", Provider: usecase.ProviderNabooPay, Reference: "n2"}); !errors.Is(err, domain.ErrUnknownPass) {
		t.Fatalf("NabooPay credit of a manual pass: %v", err)
	}
}

// TestLifetimePass: granted, it runs, issues tokens, gets no reminder and
// refuses a renewal; revoked, the pass that ran before comes back.
func TestLifetimePass(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "basic_1m", Provider: usecase.ProviderNabooPay, Reference: "r1"}); err != nil {
		t.Fatal(err)
	}
	paid, _ := f.store.Subscription(ctx, acc.ID, box)
	sub, err := f.svc.GrantLifetime(ctx, acc.ID, box, domain.TierMax)
	if err != nil || !sub.Lifetime || sub.Tier != domain.TierMax {
		t.Fatalf("grant = %+v %v", sub, err)
	}
	if _, err := f.svc.RenewPass(ctx, usecase.RenewInput{Account: acc.ID, BoxID: box, Tier: domain.TierMax, Days: 30, Reference: "m1"}); !errors.Is(err, domain.ErrLifetimePass) {
		t.Fatalf("renew a lifetime pass: %v", err)
	}
	if _, err := f.svc.ExtendPass(ctx, acc.ID, box, 5); !errors.Is(err, domain.ErrLifetimePass) {
		t.Fatalf("extend a lifetime pass: %v", err)
	}

	// Years later, the token still comes, for TokenMaxLifetime as always.
	f.advance(3 * 365 * 24 * time.Hour)
	ent, err := f.svc.IssueToken(ctx, acc.ID, box)
	if err != nil || ent.Tier != domain.TierMax || !ent.Lifetime || !ent.Claims.ExpiresAt.Equal(f.now.Add(domain.TokenMaxLifetime)) {
		t.Fatalf("token = %+v %v", ent, err)
	}
	if _, _, err := domain.Verify(f.pub, ent.Token, f.now); err != nil {
		t.Fatalf("the token does not verify: %v", err)
	}
	if n, err := f.svc.SendReminders(ctx); err != nil || n != 0 {
		t.Fatalf("reminders = %d %v, want none for a lifetime pass", n, err)
	}

	// Revoked: the Basic pass ended meanwhile, so the box is Free.
	back, err := f.svc.RevokeLifetime(ctx, acc.ID, box)
	if err != nil || back.Lifetime || back.Active(f.now) {
		t.Fatalf("revoke = %+v %v (paid until %v)", back, err, paid.ExpiresAt)
	}
	if _, err := f.svc.RevokeLifetime(ctx, acc.ID, box); !errors.Is(err, domain.ErrNotLifetime) {
		t.Fatalf("revoke twice: %v", err)
	}
	if _, err := f.svc.GrantLifetime(ctx, "00000000-0000-0000-0000-000000000000", box, domain.TierMax); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("grant to no account: %v", err)
	}
}

// TestAdjustPass is the household page's correction (issue #163): a running
// pass gets a new end, a new tier or is stopped, with no payment written;
// the next token says what the pass is now.
func TestAdjustPass(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, BoxID: box, PassCode: "max_1m", Provider: usecase.ProviderNabooPay, Reference: "r1"}); err != nil {
		t.Fatal(err)
	}
	paid, _ := f.svc.Payments(ctx, acc.ID)
	day := 24 * time.Hour

	// 1. The end, earlier then later; the past is refused.
	before, after, err := f.svc.AdjustPass(ctx, acc.ID, "zteg00000001", domain.Adjustment{End: t0.Add(5 * day)})
	if err != nil || !before.ExpiresAt.Equal(t0.Add(30*day)) || !after.ExpiresAt.Equal(t0.Add(5*day)) || after.Tier != domain.TierMax {
		t.Fatalf("end earlier = %+v → %+v, %v", before, after, err)
	}
	if _, after, err = f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{End: t0.Add(45 * day)}); err != nil || !after.ExpiresAt.Equal(t0.Add(45*day)) {
		t.Fatalf("end later = %+v, %v", after, err)
	}
	if stored, _ := f.store.Subscription(ctx, acc.ID, box); !stored.ExpiresAt.Equal(t0.Add(45 * day)) {
		t.Fatalf("stored end %v", stored.ExpiresAt)
	}
	if _, _, err := f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{End: t0.Add(-time.Hour)}); !errors.Is(err, domain.ErrEndNotAhead) {
		t.Fatalf("an end in the past: %v", err)
	}

	// 2. The tier, kept end or converted at the catalogue's ratio, which
	// follows its edited prices (issue #162).
	if _, after, err = f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{Tier: domain.TierBasic}); err != nil || after.Tier != domain.TierBasic || !after.ExpiresAt.Equal(t0.Add(45*day)) {
		t.Fatalf("Max → Basic = %+v, %v", after, err)
	}
	if _, after, err = f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{Tier: domain.TierMax, Convert: true}); err != nil || after.Tier != domain.TierMax ||
		!after.ExpiresAt.Equal(t0.Add(domain.ConvertBasicToMax(45*day, domain.DefaultCatalogue().Rate()))) {
		t.Fatalf("Basic → Max converted = %+v, %v", after, err)
	}
	if _, _, err := f.svc.EditPass(ctx, "basic_1m", domain.PassEdit{PriceXOF: 1000, Days: 30, OnSale: true}, "admin"); err != nil {
		t.Fatal(err)
	}
	maxLeft := after.ExpiresAt.Sub(t0)
	if _, after, err = f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{Tier: domain.TierBasic, Convert: true}); err != nil || after.Tier != domain.TierBasic ||
		!after.ExpiresAt.Equal(t0.Add(domain.ConvertMaxToBasic(maxLeft, domain.Rate{Basic: 1000, Max: 2000}))) {
		t.Fatalf("Max → Basic converted at 1000/2000 = %+v, %v (Max left %v)", after, err, maxLeft)
	}
	if !after.ExpiresAt.Equal(t0.Add(maxLeft * 2)) {
		t.Fatalf("Max → Basic at 1000/2000 = %v, want twice %v", after.ExpiresAt.Sub(t0), maxLeft)
	}
	ent, err := f.svc.IssueToken(ctx, acc.ID, box)
	if err != nil || ent.Tier != domain.TierBasic {
		t.Fatalf("token after the tier change = %+v, %v", ent, err)
	}

	// 3. Stop: Free at once, and the next token says so.
	f.advance(time.Hour)
	if before, after, err = f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{Stop: true}); err != nil || after.Active(f.now) || !after.ExpiresAt.Equal(f.now) || !before.Active(f.now) {
		t.Fatalf("stop = %+v → %+v, %v", before, after, err)
	}
	if ent, err := f.svc.IssueToken(ctx, acc.ID, box); err != nil || ent.Tier != domain.TierFree || ent.Token != "" {
		t.Fatalf("token after the stop = %+v, %v", ent, err)
	}
	if _, _, err := f.svc.AdjustPass(ctx, acc.ID, box, domain.Adjustment{Stop: true}); !errors.Is(err, domain.ErrNoActivePass) {
		t.Fatalf("stop twice: %v", err)
	}

	// No payment written by any of it: the revenue does not move.
	if now, _ := f.svc.Payments(ctx, acc.ID); len(now) != len(paid) {
		t.Fatalf("%d payments after the corrections, want %d", len(now), len(paid))
	}

	// A lifetime pass has its own gesture; an unknown account is not found.
	if _, err := f.svc.GrantLifetime(ctx, acc.ID, box2, domain.TierMax); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.AdjustPass(ctx, acc.ID, box2, domain.Adjustment{Stop: true}); !errors.Is(err, domain.ErrLifetimePass) {
		t.Fatalf("stop a lifetime pass: %v", err)
	}
	if _, _, err := f.svc.AdjustPass(ctx, "00000000-0000-0000-0000-000000000000", box, domain.Adjustment{Stop: true}); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("no account: %v", err)
	}
	if _, _, err := f.svc.AdjustPass(ctx, acc.ID, "not a box!", domain.Adjustment{Stop: true}); err == nil {
		t.Fatal("a bad serial was accepted")
	}
}

// A pass given « à la prochaine connexion » waits with no box: support can
// apply it to a box now, or take it back so no box ever gets it.
func TestWaitingPass_BoundByHandOrCancelled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.signIn(t)
	credit := func(ref string) {
		t.Helper()
		if _, _, err := f.svc.CreditPass(ctx, usecase.CreditInput{Account: acc.ID, PassCode: "max_1m", Provider: usecase.ProviderSupport, Reference: ref}); err != nil {
			t.Fatal(err)
		}
	}
	credit("g1")
	credit("g2")
	waiting, _ := f.svc.WaitingPasses(ctx, acc.ID)
	if len(waiting) != 2 {
		t.Fatalf("%d waiting, want 2", len(waiting))
	}

	// Cancel the first: it no longer waits, and it cannot be cancelled twice.
	got, err := f.svc.CancelWaitingPass(ctx, acc.ID, waiting[0].ID)
	if err != nil || got.Status != usecase.PaymentCancelled {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	if _, err := f.svc.CancelWaitingPass(ctx, acc.ID, waiting[0].ID); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("cancel twice: %v", err)
	}
	if left, _ := f.svc.WaitingPasses(ctx, acc.ID); len(left) != 1 || left[0].ID != waiting[1].ID {
		t.Fatalf("left waiting: %+v", left)
	}

	// Another account cannot cancel it.
	if _, err := f.svc.CancelWaitingPass(ctx, domain.AccountID("00000000-0000-0000-0000-000000000000"), waiting[1].ID); err == nil {
		t.Fatal("another account cancelled the pass")
	}

	// Bind the one left: one month of Max on the box, nothing waits any more.
	sub, n, err := f.svc.BindWaitingPasses(ctx, acc.ID, "zteg00000001")
	if err != nil || n != 1 || sub.BoxID != box || sub.Tier != domain.TierMax {
		t.Fatalf("bind = %+v %d %v", sub, n, err)
	}
	if left, _ := f.svc.WaitingPasses(ctx, acc.ID); len(left) != 0 {
		t.Fatalf("still waiting: %+v", left)
	}
	if _, _, err := f.svc.BindWaitingPasses(ctx, acc.ID, box2); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("nothing left to bind: %v", err)
	}
	if _, err := f.svc.CancelWaitingPass(ctx, acc.ID, waiting[1].ID); !errors.Is(err, usecase.ErrNotFound) {
		t.Fatalf("cancel a bound pass: %v", err)
	}
}
