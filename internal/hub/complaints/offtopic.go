package complaints

// « Hors Kergui » (issue #166): the WhatsApp messages that are not for
// Kergui. A friend, a spam or a wrong number writing to the Kergui number
// makes no complaint and gets no answer: the message is kept here for the
// back-office, out of the summary and the counts, and erased after
// OffTopicKeep (they are sometimes personal). From the back-office an
// admin may make one a complaint (« C'est une plainte », the number is a
// customer's from then on), ignore its number (its next messages come
// straight here), or delete it; and set a « numéro inconnu » complaint
// aside here (« Pas pour Kergui »). Each gesture goes to the action log.

import (
	"context"
	"errors"
	"fmt"
	"time"

	kernelauth "github.com/agile-factory/kernel/kernel/auth"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/admin/actionlog"
	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
)

// OffTopicKeep is how long a message « Hors Kergui » is kept.
const OffTopicKeep = 30 * 24 * time.Hour

// offTopicMax is how many messages the back-office's list shows.
const offTopicMax = 200

// What an admin said of a number (hub_complaint_numbers).
const (
	// MarkClient: its messages are complaints (« C'est une plainte »).
	MarkClient = "client"
	// MarkOffTopic: its messages go straight to « Hors Kergui » (« Ignorer
	// ce numéro »).
	MarkOffTopic = "offtopic"
)

// OffTopic is a WhatsApp message « Hors Kergui ».
type OffTopic struct {
	ID string `json:"id"`
	// Phone is the sender's number, masked.
	Phone string    `json:"phone"`
	Body  string    `json:"body"`
	At    time.Time `json:"at"`
	// FromComplaint is the complaint an admin set aside (« Pas pour
	// Kergui »), when the message came from one.
	FromComplaint int64 `json:"fromComplaint,omitempty"`
	// Ignored says the number is ignored: its messages come here.
	Ignored bool `json:"ignored,omitempty"`

	phone string
}

// sender says whether Kergui knows a number (an account's, a household's
// alerts number, or one an admin marked « client ») and what an admin
// marked it.
func (m *Module) sender(ctx context.Context, from alertsdomain.Phone) (known bool, mark string, err error) {
	err = m.cfg.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM hub_licensing_accounts WHERE phone = $1)
		    OR EXISTS (SELECT 1 FROM hub_whatsapp_optins WHERE phone = $1),
		       COALESCE((SELECT mark FROM hub_complaint_numbers WHERE phone = $1), '')`,
		string(from)).Scan(&known, &mark)
	return known || mark == MarkClient, mark, err
}

// keepOffTopic keeps a message « Hors Kergui ».
func (m *Module) keepOffTopic(ctx context.Context, from alertsdomain.Phone, text string) error {
	_, err := m.cfg.Pool.Exec(ctx, `
		INSERT INTO hub_complaint_offtopic (id, phone, body, created_at) VALUES ($1, $2, $3, $4)`,
		uuid.NewString(), string(from), text, m.cfg.Now().UTC())
	if err == nil && m.cfg.Logger != nil {
		m.cfg.Logger.Info("complaints: a WhatsApp message « Hors Kergui »", "from", from.Masked())
	}
	return err
}

const selectOffTopic = `
	SELECT o.id::text, o.phone, o.body, o.created_at, COALESCE(o.from_complaint, 0),
	       COALESCE(n.mark = 'offtopic', false)
	FROM hub_complaint_offtopic o LEFT JOIN hub_complaint_numbers n ON n.phone = o.phone`

func scanOffTopic(row pgx.Row) (OffTopic, error) {
	var o OffTopic
	if err := row.Scan(&o.ID, &o.phone, &o.Body, &o.At, &o.FromComplaint, &o.Ignored); err != nil {
		return o, err
	}
	o.Phone = alertsdomain.Phone(o.phone).Masked()
	return o, nil
}

// OffTopic lists the messages « Hors Kergui » of the last OffTopicKeep,
// newest first.
func (m *Module) OffTopic(ctx context.Context) ([]OffTopic, error) {
	rows, err := m.cfg.Pool.Query(ctx, selectOffTopic+`
		WHERE o.created_at > $1 ORDER BY o.created_at DESC, o.id LIMIT $2`,
		m.cfg.Now().UTC().Add(-OffTopicKeep), offTopicMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OffTopic{}
	for rows.Next() {
		o, err := scanOffTopic(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// findOffTopic reads one message « Hors Kergui ».
func (m *Module) findOffTopic(ctx context.Context, id string) (OffTopic, error) {
	if _, err := uuid.Parse(id); err != nil {
		return OffTopic{}, ErrNotFound
	}
	o, err := scanOffTopic(m.cfg.Pool.QueryRow(ctx, selectOffTopic+` WHERE o.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, ErrNotFound
	}
	return o, err
}

// markNumber records what an admin said of a number.
func (m *Module) markNumber(ctx context.Context, phone, mark string) error {
	var by *string
	if id := actorOf(ctx); id != "" {
		by = &id
	}
	_, err := m.cfg.Pool.Exec(ctx, `
		INSERT INTO hub_complaint_numbers (phone, mark, updated_at, updated_by) VALUES ($1, $2, $3, $4)
		ON CONFLICT (phone) DO UPDATE SET mark = EXCLUDED.mark, updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by`,
		phone, mark, m.cfg.Now().UTC(), by)
	return err
}

// OffTopicToComplaint is « C'est une plainte »: the message becomes a
// complaint (or one more message on the number's open or answered one),
// with no acknowledgement — the admin answers — and the number is a
// customer's from then on.
func (m *Module) OffTopicToComplaint(ctx context.Context, id string) (Complaint, error) {
	m.intake.Lock()
	defer m.intake.Unlock()
	o, err := m.findOffTopic(ctx, id)
	if err != nil {
		return Complaint{}, err
	}
	var open string
	err = m.cfg.Pool.QueryRow(ctx, `
		SELECT id::text FROM hub_complaints WHERE phone = $1 AND status IN ('open', 'answered')
		ORDER BY updated_at DESC LIMIT 1`, o.phone).Scan(&open)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		c, err := m.Open(ctx, Intake{Source: SourceWhatsApp, Category: GuessCategory(o.Body), Phone: o.phone, Body: o.Body,
			At: o.At, Told: true})
		if err != nil {
			return Complaint{}, err
		}
		open = c.ID
	case err != nil:
		return Complaint{}, err
	default:
		if _, err := m.AddCustomerMessage(ctx, open, SourceWhatsApp, o.Body); err != nil {
			return Complaint{}, err
		}
	}
	if _, err := m.cfg.Pool.Exec(ctx, `DELETE FROM hub_complaint_offtopic WHERE id = $1`, o.ID); err != nil {
		return Complaint{}, err
	}
	if err := m.markNumber(ctx, o.phone, MarkClient); err != nil {
		return Complaint{}, err
	}
	c, err := m.Find(ctx, open, false)
	if err != nil {
		return Complaint{}, err
	}
	m.record(ctx, actionlog.KindOffTopicToComplaint, c,
		fmt.Sprintf("Message WhatsApp de %s (Hors Kergui) rangé en plainte n° %d (%s) ; numéro marqué client",
			o.Phone, c.Number, c.Category),
		map[string]any{"number": c.Number, "category": c.Category, "offTopicId": o.ID, "phone": o.Phone})
	return c, nil
}

// IgnoreNumber is « Ignorer ce numéro »: the next messages of the
// message's number come straight to « Hors Kergui ».
func (m *Module) IgnoreNumber(ctx context.Context, id string) (OffTopic, error) {
	o, err := m.findOffTopic(ctx, id)
	if err != nil {
		return o, err
	}
	if err := m.markNumber(ctx, o.phone, MarkOffTopic); err != nil {
		return o, err
	}
	o.Ignored = true
	m.recordOffTopic(ctx, actionlog.KindWhatsAppNumberIgnored, o,
		fmt.Sprintf("Numéro %s ignoré : ses messages WhatsApp vont dans « Hors Kergui »", o.Phone))
	return o, nil
}

// DeleteOffTopic is « Supprimer ».
func (m *Module) DeleteOffTopic(ctx context.Context, id string) (OffTopic, error) {
	o, err := m.findOffTopic(ctx, id)
	if err != nil {
		return o, err
	}
	tag, err := m.cfg.Pool.Exec(ctx, `DELETE FROM hub_complaint_offtopic WHERE id = $1`, o.ID)
	if err != nil {
		return o, err
	}
	if tag.RowsAffected() == 0 {
		return o, ErrNotFound
	}
	m.recordOffTopic(ctx, actionlog.KindOffTopicDeleted, o,
		fmt.Sprintf("Message WhatsApp de %s supprimé de « Hors Kergui »", o.Phone))
	return o, nil
}

// NotForKergui is « Pas pour Kergui » on a « numéro inconnu » complaint:
// it leaves the complaints (their count and the admins' summary), without
// a word to the sender, and its messages go to « Hors Kergui ».
func (m *Module) NotForKergui(ctx context.Context, ref string) (Complaint, error) {
	c, err := m.Find(ctx, ref, false)
	if err != nil {
		return c, err
	}
	tx, err := m.cfg.Pool.Begin(ctx)
	if err != nil {
		return c, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var unknown bool
	if err := tx.QueryRow(ctx, `SELECT unknown_number FROM hub_complaints WHERE id = $1 FOR UPDATE`, c.ID).
		Scan(&unknown); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return c, ErrNotFound
		}
		return c, err
	}
	if !unknown {
		return c, ErrKnownNumber
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO hub_complaint_offtopic (id, phone, body, from_complaint, created_at)
		SELECT gen_random_uuid(), $2, body, $3, created_at FROM hub_complaint_messages
		WHERE complaint_id = $1 AND sender = 'customer'`, c.ID, c.Phone, c.Number); err != nil {
		return c, err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM hub_complaints WHERE id = $1`, c.ID); err != nil {
		return c, err
	}
	if err := tx.Commit(ctx); err != nil {
		return c, err
	}
	masked := alertsdomain.Phone(c.Phone).Masked()
	m.record(ctx, actionlog.KindComplaintNotForKergui, c,
		fmt.Sprintf("Plainte n° %d (numéro inconnu %s) rangée dans « Hors Kergui » : pas pour Kergui", c.Number, masked),
		map[string]any{"number": c.Number, "category": c.Category, "source": c.Source, "phone": masked})
	return c, nil
}

// PurgeOffTopic erases the messages « Hors Kergui » older than
// OffTopicKeep.
func (m *Module) PurgeOffTopic(ctx context.Context) (int64, error) {
	tag, err := m.cfg.Pool.Exec(ctx, `DELETE FROM hub_complaint_offtopic WHERE created_at <= $1`,
		m.cfg.Now().UTC().Add(-OffTopicKeep))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// recordOffTopic writes a « Hors Kergui » gesture to the action log. The
// number is masked and the message is not copied: it may be personal.
func (m *Module) recordOffTopic(ctx context.Context, kind actionlogKind, o OffTopic, summary string) {
	actionlog.Record(ctx, m.cfg.Audit, actionlog.Gesture{
		Kind: kind, TargetType: actionlog.TargetOffTopic, TargetID: o.ID, Summary: summary,
		Details: map[string]any{"phone": o.Phone, "fromComplaint": o.FromComplaint},
	})
}

// actorOf is the admin making a gesture, from the request's token.
func actorOf(ctx context.Context) string { return kernelauth.UserIDFromContext(ctx) }
