package usecase

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/licensing/domain"
)

// CatalogueTTL is how long the catalogue read from the store is reused. An
// edit made on this hub clears it at once; one made on another instance of
// the hub shows here within this time.
const CatalogueTTL = 30 * time.Second

// ErrCatalogueReadOnly is an edit on a hub with no catalogue store.
var ErrCatalogueReadOnly = errors.New("licensing: the catalogue cannot be edited on this hub")

// catalogueCache is the catalogue last read, and when.
type catalogueCache struct {
	mu   sync.Mutex
	cat  domain.Catalogue
	read time.Time
}

// Catalogue is the price list the passes are sold at now (issue #162): all
// six, on sale or not, read through a short cache. When the store cannot be
// read, the last catalogue read is used rather than failing a sale or a
// credit; with none, the error is returned.
func (s *Service) Catalogue(ctx context.Context) (domain.Catalogue, error) {
	if s.CatalogueStore == nil {
		return domain.DefaultCatalogue(), nil
	}
	s.cache.mu.Lock()
	defer s.cache.mu.Unlock()
	now := s.now()
	if s.cache.cat != nil && now.Sub(s.cache.read) < CatalogueTTL && !now.Before(s.cache.read) {
		return s.cache.cat, nil
	}
	cat, err := s.CatalogueStore.Passes(ctx)
	if err == nil {
		err = cat.Valid()
	}
	if err != nil {
		if s.cache.cat != nil {
			s.warn("licensing: catalogue not read, the last one read is used", "error", err)
			return s.cache.cat, nil
		}
		return nil, err
	}
	s.cache.cat, s.cache.read = cat, now
	return cat, nil
}

// EditPass changes a pass's price, days and « en vente » from the
// back-office (issue #162). The domain checks the bounds and that each tier
// keeps a pass on sale; by is the administrator's user id. Orders already
// opened keep their price and days (Payment.Days). It returns the pass
// before and after.
func (s *Service) EditPass(ctx context.Context, code string, e domain.PassEdit, by string) (before, after domain.Pass, err error) {
	if s.CatalogueStore == nil {
		return before, after, ErrCatalogueReadOnly
	}
	old, cur, err := s.CatalogueStore.EditPass(ctx, code, by, s.now(), func(c domain.Catalogue) (domain.Catalogue, error) {
		return c.Edit(code, e)
	})
	if err != nil {
		return before, after, err
	}
	s.cache.mu.Lock()
	s.cache.cat = nil
	s.cache.mu.Unlock()
	if before, err = old.ByCode(code); err != nil {
		return before, after, err
	}
	if after, err = cur.ByCode(code); err != nil {
		return before, after, err
	}
	s.info("licensing: catalogue pass edited", "pass", code, "by", by,
		"price_before", before.PriceXOF, "price", after.PriceXOF,
		"days_before", before.Days, "days", after.Days, "on_sale", after.OnSale)
	return before, after, nil
}

// paidPass is the pass a payment's code names, as it was sold: a catalogue
// pass (on sale or not) with the days the order was opened with when it
// kept them, or a pass renewed by hand from the back-office.
func paidPass(cat domain.Catalogue, code string, days int, provider string) (domain.Pass, error) {
	pass, err := cat.ByCode(code)
	if err != nil && (provider == "" || provider == ProviderManual || provider == ProviderSupport) {
		// The back-office renews for any number of days (issue #98);
		// only it may name such a pass, never a checkout.
		return domain.ManualPassByCode(code)
	}
	if err != nil {
		return pass, err
	}
	if days > 0 {
		pass.Days = days
	}
	return pass, nil
}
