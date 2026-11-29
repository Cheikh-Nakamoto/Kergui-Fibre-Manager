package sqlite

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/usecase/port"
)

// UsageRepo persists traffic samples and per-period consumption.
type UsageRepo struct{ db *sql.DB }

var _ port.UsageRepository = (*UsageRepo)(nil)

// NewUsageRepo wires the repository.
func NewUsageRepo(db *DB) *UsageRepo { return &UsageRepo{db: db.SQL()} }

// LastSamples returns the most recent counters stored for each device.
func (r *UsageRepo) LastSamples(ctx context.Context, routerID string) (map[domain.MAC]domain.TrafficCounters, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT mac, rx, tx, link_secs FROM traffic_last WHERE router_id=?`, routerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[domain.MAC]domain.TrafficCounters{}
	for rows.Next() {
		var macStr string
		var c domain.TrafficCounters
		if err := rows.Scan(&macStr, &c.Rx, &c.Tx, &c.LinkSecs); err != nil {
			return nil, err
		}
		mac, err := domain.ParseMAC(macStr)
		if err != nil {
			continue
		}
		out[mac] = c
	}
	return out, rows.Err()
}

// RecordSamples stores samples and adds deltas to the month and the day of
// at, in one transaction. It drops the days older than the retention
// (domain.UsageRetentionCutoff).
func (r *UsageRepo) RecordSamples(ctx context.Context, routerID string, at time.Time,
	samples map[domain.MAC]domain.TrafficCounters, deltas map[domain.MAC]domain.UsageDelta) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	period, day := domain.BillingPeriod(at), domain.UsageDay(at)
	for mac, c := range samples {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO traffic_last (router_id, mac, rx, tx, link_secs, sampled_at) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac) DO UPDATE SET
  rx=excluded.rx, tx=excluded.tx, link_secs=excluded.link_secs, sampled_at=excluded.sampled_at`,
			routerID, mac.String(), c.Rx, c.Tx, c.LinkSecs, now); err != nil {
			return err
		}
	}
	for mac, d := range deltas {
		if d.Total() == 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usage (router_id, mac, period, bytes, sent, received) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac, period) DO UPDATE SET
  bytes = bytes + excluded.bytes, sent = sent + excluded.sent, received = received + excluded.received`,
			routerID, mac.String(), period, d.Total(), d.Sent, d.Received); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO usage_daily (router_id, mac, day, bytes, sent, received) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac, day) DO UPDATE SET
  bytes = bytes + excluded.bytes, sent = sent + excluded.sent, received = received + excluded.received`,
			routerID, mac.String(), day, d.Total(), d.Sent, d.Received); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_daily WHERE router_id=? AND day < ?`,
		routerID, domain.UsageRetentionCutoff(at)); err != nil {
		return err
	}
	return tx.Commit()
}

// UsageByPeriod returns each device's consumption for period, most first:
// what this core measured merged with what the other cores did
// (RecordOthers, an imported backup) by domain.MergeUsage (#149), with the
// merged days.
func (r *UsageRepo) UsageByPeriod(ctx context.Context, routerID, period string) ([]domain.Usage, error) {
	merged, err := r.merged(ctx, routerID, "", period, period)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Usage, 0, len(merged))
	for _, u := range merged {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].MAC.String() < out[j].MAC.String()
	})
	return out, nil
}

// DeviceMonths is a device's consumption per month for the months from..to
// (YYYY-MM, both included), oldest first, merged as UsageByPeriod merges
// (its days are not returned). A month with no day kept (past the
// retention, domain.UsageRetentionMonths) is absent.
func (r *UsageRepo) DeviceMonths(ctx context.Context, routerID string, mac domain.MAC, from, to string) ([]domain.Usage, error) {
	merged, err := r.merged(ctx, routerID, mac.String(), from, to)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Usage, 0, len(merged))
	for _, u := range merged {
		if len(u.Days) == 0 {
			continue
		}
		out = append(out, domain.Usage{MAC: u.MAC, Period: u.Period, Bytes: u.Bytes, Sent: u.Sent, Received: u.Received})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Period < out[j].Period })
	return out, nil
}

// usageKey is a device's period.
type usageKey struct{ mac, period string }

// merged reads both sides of the months from..to (one device when mac is
// set) and merges each device's period. A device whose figures are all zero
// is left out.
func (r *UsageRepo) merged(ctx context.Context, routerID, mac, from, to string) (map[usageKey]domain.Usage, error) {
	own, other := map[usageKey]*domain.Usage{}, map[usageKey]*domain.Usage{}
	side := func(sides map[usageKey]*domain.Usage, k usageKey) *domain.Usage {
		u, ok := sides[k]
		if !ok {
			u = &domain.Usage{Period: k.period}
			sides[k] = u
		}
		return u
	}
	months := func(table string, sides map[usageKey]*domain.Usage) error {
		rows, err := r.db.QueryContext(ctx, `SELECT mac, period, bytes, sent, received FROM `+table+`
WHERE router_id=? AND period BETWEEN ? AND ? AND (?='' OR mac=?)`, routerID, from, to, mac, mac)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k usageKey
			var b, sent, received uint64
			if err := rows.Scan(&k.mac, &k.period, &b, &sent, &received); err != nil {
				return err
			}
			u := side(sides, k)
			u.Bytes, u.Sent, u.Received = b, sent, received
		}
		return rows.Err()
	}
	days := func(table string, sides map[usageKey]*domain.Usage) error {
		rows, err := r.db.QueryContext(ctx, `SELECT mac, day, bytes, sent, received FROM `+table+`
WHERE router_id=? AND substr(day, 1, 7) BETWEEN ? AND ? AND (?='' OR mac=?)`, routerID, from, to, mac, mac)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			var d domain.DayUsage
			if err := rows.Scan(&m, &d.Day, &d.Bytes, &d.Sent, &d.Received); err != nil {
				return err
			}
			u := side(sides, usageKey{m, d.Day[:min(7, len(d.Day))]})
			u.Days = append(u.Days, d)
		}
		return rows.Err()
	}
	for _, step := range []func() error{
		func() error { return months("usage", own) },
		func() error { return days("usage_daily", own) },
		func() error { return months("usage_others", other) },
		func() error { return days("usage_daily_others", other) },
	} {
		if err := step(); err != nil {
			return nil, err
		}
	}
	keys := map[usageKey]bool{}
	for k := range own {
		keys[k] = true
	}
	for k := range other {
		keys[k] = true
	}
	out := make(map[usageKey]domain.Usage, len(keys))
	for k := range keys {
		m, err := domain.ParseMAC(k.mac)
		if err != nil {
			continue
		}
		var o, p domain.Usage
		if u := own[k]; u != nil {
			o = *u
		}
		if u := other[k]; u != nil {
			p = *u
		}
		o.MAC, o.Period = m, k.period
		u := domain.MergeUsage(o, p)
		if u.Bytes == 0 {
			continue
		}
		out[k] = u
	}
	return out, nil
}

// RecordOthers keeps what another core measured on this box (#149): a
// relay's answer to GET /api/usage, read through the hub. Each month and day
// keeps the larger of what was kept and what comes, with that side's split:
// the same figure handed over twice counts once, and nothing is ever added
// to what this core measures itself. Days past the retention are dropped.
func (r *UsageRepo) RecordOthers(ctx context.Context, routerID string, at time.Time, usage []domain.Usage) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, u := range usage {
		if u.MAC.IsZero() || len(u.Period) != 7 {
			continue
		}
		if err := keepOthersMonth(ctx, tx, routerID, u.MAC.String(), u.Period, u.Bytes, u.Sent, u.Received); err != nil {
			return err
		}
		for _, d := range u.Days {
			if len(d.Day) != 10 || d.Day[:7] != u.Period {
				continue
			}
			if err := keepOthersDay(ctx, tx, routerID, u.MAC.String(), d); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_daily_others WHERE router_id=? AND day < ?`,
		routerID, domain.UsageRetentionCutoff(at)); err != nil {
		return err
	}
	return tx.Commit()
}

// execer is what keepOthersMonth and keepOthersDay write through: a
// transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func keepOthersMonth(ctx context.Context, x execer, routerID, mac, period string, bytes, sent, received uint64) error {
	_, err := x.ExecContext(ctx, `
INSERT INTO usage_others (router_id, mac, period, bytes, sent, received) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac, period) DO UPDATE SET
  sent     = CASE WHEN excluded.bytes > usage_others.bytes THEN excluded.sent ELSE usage_others.sent END,
  received = CASE WHEN excluded.bytes > usage_others.bytes THEN excluded.received ELSE usage_others.received END,
  bytes    = MAX(usage_others.bytes, excluded.bytes)`,
		routerID, mac, period, bytes, sent, received)
	return err
}

func keepOthersDay(ctx context.Context, x execer, routerID, mac string, d domain.DayUsage) error {
	_, err := x.ExecContext(ctx, `
INSERT INTO usage_daily_others (router_id, mac, day, bytes, sent, received) VALUES (?,?,?,?,?,?)
ON CONFLICT(router_id, mac, day) DO UPDATE SET
  sent     = CASE WHEN excluded.bytes > usage_daily_others.bytes THEN excluded.sent ELSE usage_daily_others.sent END,
  received = CASE WHEN excluded.bytes > usage_daily_others.bytes THEN excluded.received ELSE usage_daily_others.received END,
  bytes    = MAX(usage_daily_others.bytes, excluded.bytes)`,
		routerID, mac, d.Day, d.Bytes, d.Sent, d.Received)
	return err
}
