package infrastructure_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/infrastructure"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// catalogueRepo is the repository and a pool on the shared test database.
// The catalogue is one table every test of the database shares: a test
// that edits it puts the RFC-006 list back when it ends.
func catalogueRepo(t *testing.T) (*infrastructure.Repo, *pgxpool.Pool) {
	t.Helper()
	repo := newRepo(t)
	pool, err := pgxpool.New(context.Background(), os.Getenv(testDatabaseEnv))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return repo, pool
}

func resetCatalogue(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	for _, p := range domain.DefaultCatalogue() {
		if _, err := pool.Exec(context.Background(),
			`UPDATE hub_licensing_passes SET price_xof = $2, days = $3, on_sale = $4, updated_at = NULL, updated_by = NULL WHERE code = $1`,
			p.Code, p.PriceXOF, p.Days, p.OnSale); err != nil {
			t.Fatal(err)
		}
	}
}

// TestPostgres_CatalogueAfterMigrationIsTheOldOne (issue #162): the
// migration writes the catalogue the hub sold before, unchanged: six
// passes, the same days and prices, all on sale.
func TestPostgres_CatalogueAfterMigrationIsTheOldOne(t *testing.T) {
	repo, _ := catalogueRepo(t)
	got, err := repo.Passes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := domain.DefaultCatalogue()
	if len(got) != len(want) {
		t.Fatalf("%d passes in the base, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pass %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if err := got.Valid(); err != nil {
		t.Error(err)
	}
}

// TestPostgres_EditPass writes the pass with who and when, refuses what the
// domain refuses without writing, and the base's checks hold the bounds
// even against a direct write.
func TestPostgres_EditPass(t *testing.T) {
	repo, pool := catalogueRepo(t)
	t.Cleanup(func() { resetCatalogue(t, pool) })
	ctx := context.Background()
	by := uuid.NewString()
	at := time.Now().UTC().Truncate(time.Second)
	before, after, err := repo.EditPass(ctx, "max_1m", by, at, func(c domain.Catalogue) (domain.Catalogue, error) {
		return c.Edit("max_1m", domain.PassEdit{PriceXOF: 100, Days: 7, OnSale: true})
	})
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := before.ByCode("max_1m"); p.PriceXOF != 2000 {
		t.Errorf("before = %+v", p)
	}
	if p, _ := after.ByCode("max_1m"); p.PriceXOF != 100 || p.Days != 7 {
		t.Errorf("after = %+v", p)
	}
	var (
		gotAt time.Time
		gotBy string
	)
	if err := pool.QueryRow(ctx, `SELECT updated_at, updated_by::text FROM hub_licensing_passes WHERE code = 'max_1m'`).Scan(&gotAt, &gotBy); err != nil {
		t.Fatal(err)
	}
	if !gotAt.Equal(at) || gotBy != by {
		t.Errorf("updated %v by %s", gotAt, gotBy)
	}

	refused := errors.New("refused")
	if _, _, err := repo.EditPass(ctx, "max_1m", by, at, func(domain.Catalogue) (domain.Catalogue, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Fatalf("refused edit = %v", err)
	}
	if c, _ := repo.Passes(ctx); c[3].PriceXOF != 100 {
		t.Errorf("a refused edit wrote: %+v", c[3])
	}
	for _, sql := range []string{
		`UPDATE hub_licensing_passes SET price_xof = 99 WHERE code = 'max_1m'`,
		`UPDATE hub_licensing_passes SET days = 731 WHERE code = 'max_1m'`,
	} {
		if _, err := pool.Exec(ctx, sql); err == nil {
			t.Errorf("the base accepted %s", sql)
		}
	}

	// The service reads it, through its cache, and prices a checkout with it.
	now := at
	svc, _ := service(t, repo, &now)
	svc.CatalogueStore = repo
	cat, err := svc.Catalogue(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := cat.ByCode("max_1m"); p.PriceXOF != 100 {
		t.Errorf("service reads %+v", p)
	}
}

// TestPostgres_PaymentDays: a payment keeps the days it was sold with, and
// the migration fills the column of the rows written before it.
func TestPostgres_PaymentDays(t *testing.T) {
	repo, pool := catalogueRepo(t)
	ctx := context.Background()
	acc, err := repo.EnsureAccount(ctx, usecase.Account{ID: domain.AccountID(uuid.NewString()), Phone: newPhone(), CreatedAt: t0})
	if err != nil {
		t.Fatal(err)
	}
	pay := usecase.Payment{
		ID: uuid.NewString(), Provider: usecase.ProviderNabooPay, Reference: "ord-" + randHex(8),
		Account: acc.ID, PassCode: "max_1m", AmountXOF: 2000, Days: 30, Status: usecase.PaymentPending, CreatedAt: t0,
	}
	if err := repo.CreatePayment(ctx, pay); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.PaymentByRef(ctx, pay.Provider, pay.Reference); err != nil || got.Days != 30 {
		t.Fatalf("payment %+v %v", got, err)
	}

	// Rows as they were before the column: days 0.
	old := map[string]int{"max_3m": 90, "basic_12m": 365, "max_45d": 45, "kergui_max": 0}
	ids := map[string]string{}
	for code := range old {
		id := uuid.NewString()
		ids[code] = id
		if _, err := pool.Exec(ctx, `INSERT INTO hub_licensing_payments
			(id, provider, provider_ref, account_id, pass_code, amount_xof, status, created_at)
			VALUES ($1, 'manual', $2, $3, $4, 0, 'credited', $5)`, id, "old-"+randHex(8), string(acc.ID), code, t0); err != nil {
			t.Fatal(err)
		}
	}
	up, err := licensing.Migrations.ReadFile("migrations/0009_catalogue.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(up)); err != nil { // idempotent
		t.Fatal(err)
	}
	for code, want := range old {
		var days int
		if err := pool.QueryRow(ctx, `SELECT days FROM hub_licensing_payments WHERE id = $1`, ids[code]).Scan(&days); err != nil {
			t.Fatal(err)
		}
		if days != want {
			t.Errorf("%s: days %d, want %d", code, days, want)
		}
	}
}
