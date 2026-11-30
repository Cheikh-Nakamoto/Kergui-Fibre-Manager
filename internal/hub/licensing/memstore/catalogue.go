package memstore

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/usecase"
)

// Catalogue is an in-memory usecase.CatalogueStore, seeded like the hub's
// migration with the RFC-006 list (issue #162).
type Catalogue struct {
	mu   sync.Mutex
	cat  domain.Catalogue
	at   map[string]time.Time
	by   map[string]string
	Fail error // when set, Passes and EditPass return it
}

var _ usecase.CatalogueStore = (*Catalogue)(nil)

// NewCatalogue is the catalogue the migration writes.
func NewCatalogue() *Catalogue {
	return &Catalogue{cat: domain.DefaultCatalogue(), at: map[string]time.Time{}, by: map[string]string{}}
}

// Passes reads the catalogue.
func (c *Catalogue) Passes(context.Context) (domain.Catalogue, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Fail != nil {
		return nil, c.Fail
	}
	return slices.Clone(c.cat), nil
}

// EditPass applies edit under the lock, and keeps only the pass of code.
func (c *Catalogue) EditPass(_ context.Context, code, by string, at time.Time,
	edit func(domain.Catalogue) (domain.Catalogue, error)) (before, after domain.Catalogue, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.Fail != nil {
		return nil, nil, c.Fail
	}
	before = slices.Clone(c.cat)
	edited, err := edit(slices.Clone(c.cat))
	if err != nil {
		return nil, nil, err
	}
	p, err := edited.ByCode(code)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(c.cat, func(q domain.Pass) bool { return q.Code == code })
	c.cat[i].PriceXOF, c.cat[i].Days, c.cat[i].OnSale = p.PriceXOF, p.Days, p.OnSale
	c.at[code], c.by[code] = at, by
	return before, slices.Clone(c.cat), nil
}

// Updated is when and by whom the pass of code was last edited.
func (c *Catalogue) Updated(code string) (time.Time, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at[code], c.by[code]
}
