package infrastructure

import (
	"context"
	"fmt"
	"time"

	"github.com/agile-factory/kernel/kernel/txctx"
	"github.com/jackc/pgx/v5"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// The passes' catalogue (issue #162): hub_licensing_passes, one row per
// code, written by migration 0009 and edited from the back-office.

var _ usecase.CatalogueStore = (*Repo)(nil)

const passColumns = `code, tier, term, days, price_xof, on_sale`

func (r *Repo) readPasses(ctx context.Context, lock bool) (domain.Catalogue, error) {
	q := `SELECT ` + passColumns + ` FROM hub_licensing_passes ORDER BY position`
	if lock {
		q += ` FOR UPDATE`
	}
	rows, err := r.db(ctx).Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("licensing: read catalogue: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Pass, error) {
		var (
			p          domain.Pass
			tier, term string
		)
		err := row.Scan(&p.Code, &tier, &term, &p.Days, &p.PriceXOF, &p.OnSale)
		p.Tier, p.Term = domain.Tier(tier), domain.Term(term)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("licensing: read catalogue: %w", err)
	}
	return out, nil
}

// Passes reads the catalogue, in the pages' order.
func (r *Repo) Passes(ctx context.Context) (domain.Catalogue, error) {
	return r.readPasses(ctx, false)
}

// EditPass locks every row of the catalogue for the transaction, so two
// edits take turns and the « one pass on sale per tier » rule edit checks
// still holds when the row is written.
func (r *Repo) EditPass(ctx context.Context, code, by string, at time.Time,
	edit func(domain.Catalogue) (domain.Catalogue, error)) (before, after domain.Catalogue, err error) {
	err = txctx.ExecInTx(ctx, r.pool, func(ctx context.Context) error {
		if before, err = r.readPasses(ctx, true); err != nil {
			return err
		}
		edited, err := edit(before)
		if err != nil {
			return err
		}
		p, err := edited.ByCode(code)
		if err != nil {
			return err
		}
		if _, err := r.db(ctx).Exec(ctx,
			`UPDATE hub_licensing_passes SET price_xof = $2, days = $3, on_sale = $4, updated_at = $5, updated_by = NULLIF($6, '')::uuid
			 WHERE code = $1`, p.Code, p.PriceXOF, p.Days, p.OnSale, at, by); err != nil {
			return fmt.Errorf("licensing: edit catalogue: %w", err)
		}
		after, err = r.readPasses(ctx, false)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	return before, after, nil
}
