package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
)

// Submit stores a report from the app: checked, scrubbed and counted into
// its group. accountID is the licensing account the request's session
// resolved to, "" for none. A group opened, or fixed and back, is told to
// the Notifier once the report is stored, unless it was told less than
// SignalQuiet ago; a regression is audited either way.
func (m *Module) Submit(ctx context.Context, s Submission, accountID string) (Report, Group, error) {
	r, err := s.clean()
	if err != nil {
		return Report{}, Group{}, err
	}
	now := m.now()
	r.ID, r.AccountID, r.CreatedAt = uuid.NewString(), accountID, now
	var (
		g      Group
		signal SignalKind
		tell   bool
	)
	err = pgx.BeginFunc(ctx, m.cfg.Pool, func(tx pgx.Tx) error {
		// One installation's reports one at a time, so the day's cap holds.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"hub_error_reports:"+r.InstallationID); err != nil {
			return err
		}
		var today int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM hub_error_reports
			WHERE installation_id = $1 AND created_at > $2`, r.InstallationID, now.Add(-24*time.Hour)).Scan(&today); err != nil {
			return err
		}
		if today >= MaxPerDay {
			return ErrRateLimited
		}
		var err error
		if g, signal, tell, err = countInto(ctx, tx, r); err != nil {
			return err
		}
		r.GroupID = g.ID
		_, err = tx.Exec(ctx, `
			INSERT INTO hub_error_reports (id, group_id, installation_id, account_id, app_version, app_build, app_channel,
				device_platform, device_os, device_manufacturer, device_model, device_locale,
				message, context, journal, occurred_at, created_at)
			VALUES ($1, $2, $3, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14::jsonb, $15, $16, $17)`,
			r.ID, r.GroupID, r.InstallationID, r.AccountID, r.App.Version, r.App.Build, r.App.Channel,
			r.Device.Platform, r.Device.OS, r.Device.Manufacturer, r.Device.Model, r.Device.Locale,
			r.Message, string(r.Context), r.Journal, r.OccurredAt, r.CreatedAt)
		return err
	})
	if err != nil {
		return Report{}, Group{}, err
	}
	if signal == SignalRegression {
		actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
			Kind: actionlog.KindErrorGroupRegressed, TargetType: actionlog.TargetErrorGroup, TargetID: g.ID,
			Summary: fmt.Sprintf("Erreur « %s » (%s) revenue dans le build %d : corrigée dans le build %d, elle repasse en « nouvelle »",
				g.Title, g.Platform, r.App.Build, g.FixedInBuild),
			Details: map[string]any{"platform": g.Platform, "stage": g.Stage, "code": g.Code,
				"build": r.App.Build, "fixedInBuild": g.FixedInBuild, "report": r.ID},
		})
	}
	if tell && m.cfg.Notifier != nil {
		if err := m.cfg.Notifier.Notify(ctx, Signal{Kind: signal, Group: g, Report: r}); err != nil {
			m.warn("diagnostics: the admins were not told", "signal", signal, "group", g.ID, "error", err)
		}
	}
	return r, g, nil
}

// countInto counts r into its group, opening it on its first report. The
// signal is SignalNewGroup for a group opened, SignalRegression for a fixed
// one back, "" otherwise; tell says whether the Notifier hears of it: a
// group is told at most once in SignalQuiet, which the group's row lock
// makes hold for two phones at once.
func countInto(ctx context.Context, tx pgx.Tx, r Report) (g Group, signal SignalKind, tell bool, err error) {
	fp := fingerprint(r.Device.Platform, r.Stage, r.Code)
	g, err = scanGroup(tx.QueryRow(ctx, `SELECT `+groupColumns+` FROM hub_error_groups g WHERE g.fingerprint = $1 FOR UPDATE`, fp))
	if errors.Is(err, pgx.ErrNoRows) {
		g = newGroup(r.Device.Platform, r.Stage, r.Code, r.App.Build, r.CreatedAt)
		g.ID = uuid.NewString()
		tag, err := tx.Exec(ctx, `
			INSERT INTO hub_error_groups (id, fingerprint, platform, stage, code, title, status,
				first_seen, last_seen, min_build, max_build, report_count, signaled_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $8)
			ON CONFLICT (fingerprint) DO NOTHING`,
			g.ID, g.Fingerprint, g.Platform, g.Stage, g.Code, g.Title, g.Status,
			g.FirstSeen, g.LastSeen, g.MinBuild, g.MaxBuild, g.Reports)
		if err != nil {
			return Group{}, "", false, err
		}
		if tag.RowsAffected() == 1 {
			return g, SignalNewGroup, true, nil
		}
		// Another phone's report opened it meanwhile: count into that one.
		g, err = scanGroup(tx.QueryRow(ctx, `SELECT `+groupColumns+` FROM hub_error_groups g WHERE g.fingerprint = $1 FOR UPDATE`, fp))
	}
	if err != nil {
		return Group{}, "", false, err
	}
	if g.absorb(r.App.Build, r.CreatedAt) {
		signal = SignalRegression
		var last *time.Time
		if err := tx.QueryRow(ctx, `SELECT signaled_at FROM hub_error_groups WHERE id = $1`, g.ID).Scan(&last); err != nil {
			return Group{}, "", false, err
		}
		tell = last == nil || !r.CreatedAt.Before(last.Add(SignalQuiet))
	}
	_, err = tx.Exec(ctx, `UPDATE hub_error_groups SET status = $2, last_seen = $3, min_build = $4, max_build = $5,
		report_count = $6, signaled_at = CASE WHEN $7 THEN $8 ELSE signaled_at END WHERE id = $1`,
		g.ID, g.Status, g.LastSeen, g.MinBuild, g.MaxBuild, g.Reports, tell, r.CreatedAt)
	return g, signal, tell, err
}

// groupColumns are a group's own columns, as scanGroup reads them.
const groupColumns = `g.id, g.fingerprint, g.platform, g.stage, g.code, g.title, g.status, COALESCE(g.fixed_in_build, 0),
	g.note, g.first_seen, g.last_seen, g.min_build, g.max_build, g.report_count`

// groupCounts are the counts made when read: the reports since $1, and the
// installations of the reports kept.
const groupCounts = `,
	(SELECT count(*) FROM hub_error_reports r WHERE r.group_id = g.id AND r.created_at > $1),
	(SELECT count(DISTINCT r.installation_id) FROM hub_error_reports r WHERE r.group_id = g.id)`

func scanGroup(row pgx.Row, counts ...any) (Group, error) {
	var g Group
	dest := append([]any{&g.ID, &g.Fingerprint, &g.Platform, &g.Stage, &g.Code, &g.Title, &g.Status, &g.FixedInBuild,
		&g.Note, &g.FirstSeen, &g.LastSeen, &g.MinBuild, &g.MaxBuild, &g.Reports}, counts...)
	err := row.Scan(dest...)
	g.FirstSeen, g.LastSeen = g.FirstSeen.UTC(), g.LastSeen.UTC()
	return g, err
}

func scanCountedGroup(row pgx.Row) (Group, error) {
	var day, phones int64
	g, err := scanGroup(row, &day, &phones)
	g.Reports24h, g.Phones = day, phones
	return g, err
}

// Groups lists the groups, last seen first, of one status or ("") all.
func (m *Module) Groups(ctx context.Context, status string) ([]Group, error) {
	if status != "" && !slices.Contains(Statuses, status) {
		return nil, invalid("status: one of %s", strings.Join(Statuses, ", "))
	}
	rows, err := m.cfg.Pool.Query(ctx, `SELECT `+groupColumns+groupCounts+` FROM hub_error_groups g
		WHERE ($2 = '' OR g.status = $2) ORDER BY g.last_seen DESC, g.id LIMIT $3`,
		m.now().Add(-24*time.Hour), status, maxGroups)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		g, err := scanCountedGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Group reads a group with its counts, and its last reports, journal
// included.
func (m *Module) Group(ctx context.Context, id string) (Group, []Report, error) {
	g, err := m.group(ctx, id)
	if err != nil {
		return Group{}, nil, err
	}
	rows, err := m.cfg.Pool.Query(ctx, `
		SELECT id, installation_id, COALESCE(account_id::text, ''), app_version, app_build, app_channel,
		       device_platform, device_os, device_manufacturer, device_model, device_locale,
		       message, context, journal, occurred_at, created_at
		FROM hub_error_reports WHERE group_id = $1 ORDER BY created_at DESC, id LIMIT $2`, g.ID, detailReports)
	if err != nil {
		return Group{}, nil, err
	}
	defer rows.Close()
	reports := []Report{}
	for rows.Next() {
		r := Report{GroupID: g.ID, Stage: g.Stage, Code: g.Code}
		var ctxJSON []byte
		if err := rows.Scan(&r.ID, &r.InstallationID, &r.AccountID, &r.App.Version, &r.App.Build, &r.App.Channel,
			&r.Device.Platform, &r.Device.OS, &r.Device.Manufacturer, &r.Device.Model, &r.Device.Locale,
			&r.Message, &ctxJSON, &r.Journal, &r.OccurredAt, &r.CreatedAt); err != nil {
			return Group{}, nil, err
		}
		r.Context = ctxJSON
		r.OccurredAt, r.CreatedAt = r.OccurredAt.UTC(), r.CreatedAt.UTC()
		reports = append(reports, r)
	}
	return g, reports, rows.Err()
}

// group reads one group with its counts.
func (m *Module) group(ctx context.Context, id string) (Group, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Group{}, ErrNotFound
	}
	g, err := scanCountedGroup(m.cfg.Pool.QueryRow(ctx, `SELECT `+groupColumns+groupCounts+`
		FROM hub_error_groups g WHERE g.id = $2`, m.now().Add(-24*time.Hour), id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Group{}, ErrNotFound
	}
	return g, err
}

// SetStatus sets what an admin decided on a group (its status, the build
// that fixes it, its note, its title) and audits it as the admin of ctx.
func (m *Module) SetStatus(ctx context.Context, id string, c Change) (Group, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Group{}, ErrNotFound
	}
	var before, after Group
	err := pgx.BeginFunc(ctx, m.cfg.Pool, func(tx pgx.Tx) error {
		g, err := scanGroup(tx.QueryRow(ctx, `SELECT `+groupColumns+` FROM hub_error_groups g WHERE g.id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		before, after = g, g
		if err := c.apply(&after); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE hub_error_groups SET status = $2, fixed_in_build = NULLIF($3, 0), note = $4, title = $5
			WHERE id = $1`, id, after.Status, after.FixedInBuild, after.Note, after.Title)
		return err
	})
	if err != nil {
		return Group{}, err
	}
	actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
		Kind: actionlog.KindErrorGroupStatusSet, TargetType: actionlog.TargetErrorGroup, TargetID: after.ID,
		Summary: fmt.Sprintf("Erreur « %s » (%s) : %s → %s", after.Title, after.Platform, statusLabel(before), statusLabel(after)),
		Details: map[string]any{"platform": after.Platform, "stage": after.Stage, "code": after.Code,
			"from": before.Status, "status": after.Status, "fixedInBuild": after.FixedInBuild,
			"note": after.Note, "title": after.Title},
	})
	return m.group(ctx, id)
}

// statusLabel is a group's status as the action log says it.
func statusLabel(g Group) string {
	switch g.Status {
	case StatusFixing:
		return "« en cours »"
	case StatusFixed:
		return fmt.Sprintf("« corrigée dans le build %d »", g.FixedInBuild)
	case StatusIgnored:
		return "« ignorée »"
	default:
		return "« nouvelle »"
	}
}

// Purge erases the reports older than Keep, on the module's clock; their
// groups stay, with their counts. What it erased is logged.
func (m *Module) Purge(ctx context.Context) (int64, error) {
	before := m.now().Add(-Keep)
	tag, err := m.cfg.Pool.Exec(ctx, `DELETE FROM hub_error_reports WHERE created_at <= $1`, before)
	if err != nil {
		return 0, err
	}
	n := tag.RowsAffected()
	if n > 0 {
		m.info("diagnostics: old error reports erased", "before", before.Format(time.RFC3339), "reports", n)
	}
	return n, nil
}
