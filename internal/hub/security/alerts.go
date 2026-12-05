// Package security tells the hub's admins on WhatsApp when the hub sees
// signs of an attack (issue #181): a back-office login, passwords wrong in
// series, a burst of rate-limited requests, agent tokens or webhook secrets
// refused.
//
// The admins are the complaints' admin numbers, told through the
// back-office's WhatsApp queue, like internal/hub/diagnostics/whatsapp.go.
// Every counter lives in memory: a restart forgets them, which is accepted.
// The queue also carries the customers' answers, so each alert kind speaks
// at most once per KindQuiet and the whole hub at most MaxPerDay times in
// 24 hours.
package security

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	alertsdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/alerts/domain"
	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/messages"
)

// Queue is the back-office's WhatsApp queue (the messages module).
type Queue interface {
	EnqueueWhatsApp(ctx context.Context, d messages.Direct) error
}

// Config holds the switch, thresholds and windows. A zero or negative
// number or duration means its DefaultConfig value.
type Config struct {
	Enabled          bool          // KERGUI_HUB_SECURITY_ALERTS, default true
	LoginQuiet       time.Duration // same account+IP not told again within it
	FailedThreshold  int           // failed logins in FailedWindow that alert
	FailedWindow     time.Duration
	BlockedThreshold int // HTTP 429 answers in BlockedWindow that alert
	BlockedWindow    time.Duration
	DeniedThreshold  int // relay token / webhook secret refusals in DeniedWindow that alert
	DeniedWindow     time.Duration
	KindQuiet        time.Duration // at most one message per alert kind within it
	MaxPerDay        int           // security alerts per 24 hours, whole hub, all kinds
}

// DefaultConfig is issue #181's values.
func DefaultConfig() Config {
	return Config{
		Enabled:          true,
		LoginQuiet:       12 * time.Hour,
		FailedThreshold:  5,
		FailedWindow:     10 * time.Minute,
		BlockedThreshold: 100,
		BlockedWindow:    5 * time.Minute,
		DeniedThreshold:  20,
		DeniedWindow:     10 * time.Minute,
		KindQuiet:        30 * time.Minute,
		MaxPerDay:        20,
	}
}

// withDefaults replaces the unset fields by their default.
func (c Config) withDefaults() Config {
	d := DefaultConfig()
	dur := func(v *time.Duration, def time.Duration) {
		if *v <= 0 {
			*v = def
		}
	}
	num := func(v *int, def int) {
		if *v <= 0 {
			*v = def
		}
	}
	dur(&c.LoginQuiet, d.LoginQuiet)
	num(&c.FailedThreshold, d.FailedThreshold)
	dur(&c.FailedWindow, d.FailedWindow)
	num(&c.BlockedThreshold, d.BlockedThreshold)
	dur(&c.BlockedWindow, d.BlockedWindow)
	num(&c.DeniedThreshold, d.DeniedThreshold)
	dur(&c.DeniedWindow, d.DeniedWindow)
	dur(&c.KindQuiet, d.KindQuiet)
	num(&c.MaxPerDay, d.MaxPerDay)
	return c
}

// Observer is what the HTTP middleware calls; *Alerts implements it. The
// methods return nothing: an alert that cannot go is logged, never a
// failure of the request that raised it.
type Observer interface {
	// LoginSucceeded is a successful back-office login.
	LoginSucceeded(ctx context.Context, account, ip string)
	// LoginFailed is a refused back-office login; account is what was
	// typed, chosen by whoever tried: it is only ever hashed.
	LoginFailed(ctx context.Context, account, ip string)
	// Blocked is an HTTP 429; route is the limited prefix, like
	// "/api/v1/auth/".
	Blocked(ctx context.Context, ip, route string)
	// Denied is a refused relay agent token or WhatsApp webhook secret.
	Denied(ctx context.Context, ip string)
}

var _ Observer = (*Alerts)(nil)

// Alerts counts the signs and tells the admins. Its zero state is ready;
// set the exported fields before the first call and do not change them
// after. Safe for concurrent use.
type Alerts struct {
	Cfg Config
	// Admins are the numbers told: the complaints' admins.
	Admins func(ctx context.Context) ([]string, error)
	// Linked says whether the WhatsApp session is linked; nil means it is.
	// Unlinked, an alert is a warning in the log and nothing is queued.
	Linked func(ctx context.Context) bool
	Queue  Queue
	Log    *slog.Logger     // nil => slog.Default()
	Now    func() time.Time // nil => time.Now

	mu sync.Mutex
	// logins are the account+IP hashes told, with when.
	logins map[string]time.Time
	kinds  [kindCount]kindState
	// told are the alerts sent in the last 24 hours, for MaxPerDay.
	told []time.Time
}

type kind int

const (
	kindFailed kind = iota
	kindBlocked
	kindDenied
	kindCount
)

// refName is the kind in a ref and a log line.
func (k kind) refName() string {
	return [...]string{"failed-login", "blocked", "denied"}[k]
}

// maxEvents bounds the events one kind keeps between two messages; past
// it the oldest are only counted.
const maxEvents = 10000

type event struct {
	at      time.Time
	ip      string
	route   string // Blocked only
	account string // LoginFailed only: a hash of what was typed
}

// kindState is one alert kind's events since its previous message.
type kindState struct {
	events []event
	// dropped are events past maxEvents, counted but forgotten, and
	// firstAt the oldest event counted, dropped ones included.
	dropped int
	firstAt time.Time
	// lastSent is the kind's previous message (zero: none yet).
	lastSent time.Time
	// held is set when the threshold was reached within KindQuiet: the
	// events since the previous message are then all kept for the next
	// one, not only those in the window.
	held bool
}

// Display caps of the lists in the messages.
const (
	failedIPs  = 5
	deniedIPs  = 5
	blockedTop = 3
	maxAccount = 64
	maxIP      = 64
	maxRoute   = 64
)

// LoginSucceeded tells the admins at once, unless this account was told
// from this IP within LoginQuiet.
func (a *Alerts) LoginSucceeded(ctx context.Context, account, ip string) {
	cfg := a.Cfg.withDefaults()
	if !a.Cfg.Enabled {
		return
	}
	now := a.now()
	key := hash(account + "\x00" + ip)
	a.mu.Lock()
	if a.logins == nil {
		a.logins = make(map[string]time.Time)
	}
	for k, t := range a.logins {
		if now.Sub(t) >= cfg.LoginQuiet {
			delete(a.logins, k)
		}
	}
	if _, told := a.logins[key]; told {
		a.mu.Unlock()
		return
	}
	a.logins[key] = now
	a.mu.Unlock()

	text := fmt.Sprintf("Kergui hub, sécurité : connexion au back-office avec %s, depuis %s, à %s. Si ce n'est pas toi, change le mot de passe tout de suite.",
		clean(account, maxAccount), clean(ip, maxIP), now.In(dakar).Format("15:04"))
	ref := fmt.Sprintf("security:login:%s:%d", key[:16], now.UnixNano())
	a.deliver(ctx, "login", text, ref)
}

// LoginFailed counts a refused login.
func (a *Alerts) LoginFailed(ctx context.Context, account, ip string) {
	a.observe(ctx, kindFailed, event{ip: clean(ip, maxIP), account: hash(account)})
}

// Blocked counts an HTTP 429.
func (a *Alerts) Blocked(ctx context.Context, ip, route string) {
	a.observe(ctx, kindBlocked, event{ip: clean(ip, maxIP), route: clean(route, maxRoute)})
}

// Denied counts a refused relay token or webhook secret.
func (a *Alerts) Denied(ctx context.Context, ip string) {
	a.observe(ctx, kindDenied, event{ip: clean(ip, maxIP)})
}

// observe records e and, when its kind's threshold is reached in its
// window outside KindQuiet, tells the admins about every event since the
// kind's previous message, then starts the kind over.
func (a *Alerts) observe(ctx context.Context, k kind, e event) {
	if !a.Cfg.Enabled {
		return
	}
	cfg := a.Cfg.withDefaults()
	threshold, window := cfg.FailedThreshold, cfg.FailedWindow
	switch k {
	case kindBlocked:
		threshold, window = cfg.BlockedThreshold, cfg.BlockedWindow
	case kindDenied:
		threshold, window = cfg.DeniedThreshold, cfg.DeniedWindow
	}
	now := a.now()
	e.at = now

	a.mu.Lock()
	s := &a.kinds[k]
	if !s.held {
		// Nothing is waiting for a message: only the window counts.
		kept := s.events[:0]
		for _, old := range s.events {
			if now.Sub(old.at) < window {
				kept = append(kept, old)
			}
		}
		s.events, s.dropped = kept, 0
		if len(kept) > 0 {
			s.firstAt = kept[0].at
		}
	}
	if len(s.events) == 0 && s.dropped == 0 {
		s.firstAt = now
	}
	if len(s.events) >= maxEvents {
		s.events = append(s.events[:0], s.events[1:]...)
		s.dropped++
	}
	s.events = append(s.events, e)

	inWindow := 0
	for i := len(s.events) - 1; i >= 0 && now.Sub(s.events[i].at) < window; i-- {
		inWindow++
	}
	if inWindow < threshold {
		a.mu.Unlock()
		return
	}
	if !s.lastSent.IsZero() && now.Sub(s.lastSent) < cfg.KindQuiet {
		s.held = true
		a.mu.Unlock()
		return
	}
	text := alertText(k, s, now)
	*s = kindState{lastSent: now}
	a.mu.Unlock()

	a.deliver(ctx, k.refName(), text, fmt.Sprintf("security:%s:%d", k.refName(), now.UnixNano()))
}

// alertText is the message for a kind's events since its previous one.
func alertText(k kind, s *kindState, now time.Time) string {
	n := len(s.events) + s.dropped
	took := formatDuration(now.Sub(s.firstAt))
	switch k {
	case kindFailed:
		accounts := map[string]bool{}
		for _, e := range s.events {
			accounts[e.account] = true
		}
		comptes := "comptes essayés"
		if len(accounts) == 1 {
			comptes = "compte essayé"
		}
		return fmt.Sprintf("Kergui hub, sécurité : %d %s au back-office en %s (%d %s ; IP : %s).",
			n, plural(n, "mot de passe faux", "mots de passe faux"), took, len(accounts), comptes,
			list(top(s.events, func(e event) string { return e.ip }), failedIPs))
	case kindBlocked:
		return fmt.Sprintf("Kergui hub, sécurité : %d %s en %s (IP : %s ; routes : %s).",
			n, plural(n, "requête bloquée", "requêtes bloquées"), took,
			head(top(s.events, func(e event) string { return e.ip }), blockedTop),
			head(top(s.events, func(e event) string { return e.route }), blockedTop))
	default:
		return fmt.Sprintf("Kergui hub, sécurité : %d %s au relais ou au webhook WhatsApp en %s (IP : %s).",
			n, plural(n, "accès refusé", "accès refusés"), took,
			list(top(s.events, func(e event) string { return e.ip }), deniedIPs))
	}
}

// deliver queues text to each admin number, unless the session is not
// linked, there is no admin number, or MaxPerDay alerts went in the last
// 24 hours: then it logs one warning. It never fails.
func (a *Alerts) deliver(ctx context.Context, what, text, ref string) {
	log := a.log()
	// The request that raised the alert may end before the queue is
	// written.
	ctx = context.WithoutCancel(ctx)
	if a.Linked != nil && !a.Linked(ctx) {
		log.Warn("security alert not sent: WhatsApp session not linked", "alert", what)
		return
	}
	var numbers []string
	var err error
	if a.Admins != nil {
		numbers, err = a.Admins(ctx)
	}
	if err != nil {
		log.Warn("security alert not sent: admin numbers unreadable", "alert", what, "err", err)
		return
	}
	if len(numbers) == 0 {
		log.Warn("security alert not sent: no admin number (back-office « Plaintes » page)", "alert", what)
		return
	}
	if !a.allow() {
		log.Warn("security alert dropped: daily cap reached", "alert", what, "max_per_day", a.Cfg.withDefaults().MaxPerDay)
		return
	}
	if a.Queue == nil {
		log.Warn("security alert not sent: no WhatsApp queue", "alert", what)
		return
	}
	for _, num := range numbers {
		phone, err := alertsdomain.ParsePhone(num)
		if err != nil {
			log.Warn("security alert: bad admin number", "alert", what, "phone", alertsdomain.Phone(num).Masked(), "err", err)
			continue
		}
		if err := a.Queue.EnqueueWhatsApp(ctx, messages.Direct{Phone: phone, Text: text, Ref: ref}); err != nil {
			log.Warn("security alert not queued", "alert", what, "phone", phone.Masked(), "err", err)
		}
	}
}

// allow counts one more alert in the last 24 hours, unless there are
// MaxPerDay already.
func (a *Alerts) allow() bool {
	now := a.now()
	max := a.Cfg.withDefaults().MaxPerDay
	a.mu.Lock()
	defer a.mu.Unlock()
	kept := a.told[:0]
	for _, t := range a.told {
		if now.Sub(t) < 24*time.Hour {
			kept = append(kept, t)
		}
	}
	a.told = kept
	if len(a.told) >= max {
		return false
	}
	a.told = append(a.told, now)
	return true
}

func (a *Alerts) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Alerts) log() *slog.Logger {
	if a.Log != nil {
		return a.Log
	}
	return slog.Default()
}

// dakar is the admins' clock: UTC all year, no daylight saving.
var dakar = func() *time.Location {
	if loc, err := time.LoadLocation("Africa/Dakar"); err == nil {
		return loc
	}
	return time.FixedZone("GMT", 0)
}()

// formatDuration is a span in French, in whole minutes, at least one:
// « 4 min », « 1 h », « 1 h 12 min ».
func formatDuration(d time.Duration) string {
	m := int(d / time.Minute)
	if m < 1 {
		m = 1
	}
	if m < 60 {
		return fmt.Sprintf("%d min", m)
	}
	if m%60 == 0 {
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// top is the distinct non-empty values of events, most frequent first,
// ties in order of first appearance.
func top(events []event, value func(event) string) []string {
	count := map[string]int{}
	var order []string
	for _, e := range events {
		v := value(e)
		if v == "" {
			continue
		}
		if count[v] == 0 {
			order = append(order, v)
		}
		count[v]++
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	return order
}

// list joins the first max values and counts the rest: « a, b et 3
// autres ».
func list(values []string, max int) string {
	if len(values) == 0 {
		return "inconnue"
	}
	if len(values) <= max {
		return strings.Join(values, ", ")
	}
	rest := len(values) - max
	return strings.Join(values[:max], ", ") + " et " + strconv.Itoa(rest) + plural(rest, " autre", " autres")
}

// head joins the first max values, no more: the « top 3 » lists.
func head(values []string, max int) string {
	if len(values) > max {
		values = values[:max]
	}
	return list(values, max)
}

// clean is s without control or format characters (newlines, direction
// overrides), trimmed and cut to max runes: a value from a request, safe
// to put in a message.
func clean(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if n == max {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// hash is a hex SHA-256: what is kept of a typed account, never the text.
func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
