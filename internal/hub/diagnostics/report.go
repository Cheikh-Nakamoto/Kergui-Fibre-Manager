package diagnostics

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	releasesdomain "github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/hub/releases/domain"
)

// Stages are the steps of the app where a blocking failure is reported.
var Stages = []string{
	"permission", "reach", "tls", "login", "first_password", "setup", "session", "boot", "crash_js", "crash_native",
}

// Channels are how the reporting build reached the phone.
var Channels = []string{"play", "website", "dev"}

// Platforms are the phones' operating systems.
var Platforms = []string{"android", "ios"}

// A group's statuses.
const (
	StatusNew     = "new"
	StatusFixing  = "fixing"
	StatusFixed   = "fixed"
	StatusIgnored = "ignored"
)

// Statuses are every group status.
var Statuses = []string{StatusNew, StatusFixing, StatusFixed, StatusIgnored}

// Limits of what a report may carry.
const (
	// MaxBody bounds the app's request.
	MaxBody = 96 << 10
	// MaxCode is the error code's length.
	MaxCode = 64
	// MaxMessage is what the screen showed, in characters.
	MaxMessage = 300
	// MaxContext is the free context, in bytes of JSON.
	MaxContext = 8 << 10
	// MaxJournal is the journal kept, in bytes: past it the most recent
	// end is kept.
	MaxJournal = 64 << 10
	// MaxVersion is the app's version name.
	MaxVersion = 32
	// MaxDeviceField is each of the device's texts (os, manufacturer,
	// model, locale).
	MaxDeviceField = 64
	// MaxTitle and MaxNote bound what an admin writes on a group.
	MaxTitle = 120
	MaxNote  = 2000
)

// Errors.
var (
	// ErrInvalid wraps the reason a report or a change is refused.
	ErrInvalid = errors.New("diagnostics: invalid")
	// ErrRateLimited is an installation past its reports for the day.
	ErrRateLimited = errors.New("diagnostics: too many reports")
	// ErrNotFound is a group id that does not exist.
	ErrNotFound = errors.New("diagnostics: not found")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

var (
	codePattern    = regexp.MustCompile(`^[A-Z0-9_.:-]+$`)
	versionPattern = regexp.MustCompile(`^[0-9A-Za-z._+-]+$`)
)

// App is the build that reported.
type App struct {
	Version string `json:"version"`
	Build   int64  `json:"build"`
	Channel string `json:"channel"`
}

// Device is the phone that reported.
type Device struct {
	Platform     string `json:"platform"`
	OS           string `json:"os"`
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Locale       string `json:"locale"`
}

// Submission is a report as the app sends it.
type Submission struct {
	InstallationID string          `json:"installationId"`
	OccurredAt     string          `json:"occurredAt"`
	Stage          string          `json:"stage"`
	Code           string          `json:"code"`
	Message        string          `json:"message"`
	App            App             `json:"app"`
	Device         Device          `json:"device"`
	Context        json.RawMessage `json:"context"`
	Journal        string          `json:"journal"`
}

// Report is one stored report, scrubbed.
type Report struct {
	ID             string          `json:"id"`
	GroupID        string          `json:"groupId"`
	InstallationID string          `json:"installationId"`
	AccountID      string          `json:"accountId,omitempty"`
	Stage          string          `json:"stage"`
	Code           string          `json:"code"`
	Message        string          `json:"message"`
	App            App             `json:"app"`
	Device         Device          `json:"device"`
	Context        json.RawMessage `json:"context"`
	Journal        string          `json:"journal"`
	OccurredAt     time.Time       `json:"occurredAt"`
	CreatedAt      time.Time       `json:"createdAt"`
}

// clean checks a submission and returns the report to store: its texts
// scrubbed, its journal cut to its most recent MaxJournal bytes.
func (s Submission) clean() (Report, error) {
	if err := releasesdomain.ValidateInstallationID(s.InstallationID); err != nil {
		return Report{}, invalid("installationId: %d to %d letters, digits, '-' or '_'",
			releasesdomain.MinInstallationIDLen, releasesdomain.MaxInstallationIDLen)
	}
	at, err := time.Parse(time.RFC3339, s.OccurredAt)
	if err != nil {
		return Report{}, invalid("occurredAt: an RFC 3339 date")
	}
	if !slices.Contains(Stages, s.Stage) {
		return Report{}, invalid("stage: one of %s", strings.Join(Stages, ", "))
	}
	if len(s.Code) > MaxCode || !codePattern.MatchString(s.Code) {
		return Report{}, invalid("code: 1 to %d of A-Z 0-9 _ . : -", MaxCode)
	}
	message := cleanText(s.Message)
	if utf8.RuneCountInString(message) > MaxMessage {
		return Report{}, invalid("message: at most %d characters", MaxMessage)
	}
	if len(s.App.Version) > MaxVersion || !versionPattern.MatchString(s.App.Version) {
		return Report{}, invalid("app.version: 1 to %d of 0-9 A-Z a-z . _ + -", MaxVersion)
	}
	if s.App.Build < 1 || s.App.Build > releasesdomain.MaxBuild {
		return Report{}, invalid("app.build: 1 to %d", releasesdomain.MaxBuild)
	}
	if !slices.Contains(Channels, s.App.Channel) {
		return Report{}, invalid("app.channel: one of %s", strings.Join(Channels, ", "))
	}
	if !slices.Contains(Platforms, s.Device.Platform) {
		return Report{}, invalid("device.platform: one of %s", strings.Join(Platforms, ", "))
	}
	device := Device{Platform: s.Device.Platform}
	for _, f := range []struct {
		name string
		in   string
		out  *string
	}{
		{"os", s.Device.OS, &device.OS},
		{"manufacturer", s.Device.Manufacturer, &device.Manufacturer},
		{"model", s.Device.Model, &device.Model},
		{"locale", s.Device.Locale, &device.Locale},
	} {
		v := strings.TrimSpace(cleanText(f.in))
		if utf8.RuneCountInString(v) > MaxDeviceField {
			return Report{}, invalid("device.%s: at most %d characters", f.name, MaxDeviceField)
		}
		*f.out = v
	}
	ctxJSON := json.RawMessage("{}")
	if raw := strings.TrimSpace(string(s.Context)); raw != "" && raw != "null" {
		if len(s.Context) > MaxContext {
			return Report{}, invalid("context: at most %d bytes of JSON", MaxContext)
		}
		if ctxJSON, err = scrubContext(s.Context); err != nil {
			return Report{}, invalid("context: a JSON object")
		}
	}
	return Report{
		InstallationID: s.InstallationID, Stage: s.Stage, Code: s.Code,
		Message: scrub(message), App: s.App, Device: device, Context: ctxJSON,
		Journal: capJournal(scrub(cleanText(s.Journal))), OccurredAt: at.UTC(),
	}, nil
}

// capJournal keeps the most recent MaxJournal bytes, on a character
// boundary. It cuts after scrubbing, so a cut never leaves half a MAC or a
// number unmasked.
func capJournal(s string) string {
	if len(s) <= MaxJournal {
		return s
	}
	s = s[len(s)-MaxJournal:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

// fingerprint is what groups reports: one platform, one stage, one code.
func fingerprint(platform, stage, code string) string {
	return platform + "/" + stage + "/" + code
}

// Group is the reports of one platform, stage and code.
type Group struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Platform    string `json:"platform"`
	Stage       string `json:"stage"`
	Code        string `json:"code"`
	// Title is « stage · code » until an admin renames it.
	Title  string `json:"title"`
	Status string `json:"status"`
	// FixedInBuild is the build an admin said fixes it, 0 for none.
	FixedInBuild int64     `json:"fixedInBuild"`
	Note         string    `json:"note"`
	FirstSeen    time.Time `json:"firstSeen"`
	LastSeen     time.Time `json:"lastSeen"`
	MinBuild     int64     `json:"minBuild"`
	MaxBuild     int64     `json:"maxBuild"`
	// Reports counts every report ever received, the purged ones included.
	Reports int64 `json:"reports"`
	// Reports24h and Phones are counted when read, on the reports kept:
	// those of the last 24 hours, and the distinct installations.
	Reports24h int64 `json:"reports24h"`
	Phones     int64 `json:"phones"`
}

// defaultTitle is a group's title until an admin renames it.
func defaultTitle(stage, code string) string { return stage + " · " + code }

// newGroup is the group a first report opens.
func newGroup(platform, stage, code string, build int64, at time.Time) Group {
	return Group{
		Fingerprint: fingerprint(platform, stage, code), Platform: platform, Stage: stage, Code: code,
		Title: defaultTitle(stage, code), Status: StatusNew, FirstSeen: at, LastSeen: at,
		MinBuild: build, MaxBuild: build, Reports: 1,
	}
}

// absorb counts one more report into g. A fixed group seen again from the
// build that fixed it, or a later one, is back to new: regressed says so.
// An ignored group stays ignored.
func (g *Group) absorb(build int64, at time.Time) (regressed bool) {
	g.Reports++
	g.MinBuild = min(g.MinBuild, build)
	g.MaxBuild = max(g.MaxBuild, build)
	if at.After(g.LastSeen) {
		g.LastSeen = at
	}
	if g.Status == StatusFixed && build >= g.FixedInBuild {
		g.Status = StatusNew
		return true
	}
	return false
}

// Change is what an admin sets on a group. Nil leaves a field as it is.
type Change struct {
	Status string `json:"status"`
	// FixedInBuild is required with fixed, and only read with it.
	FixedInBuild int64   `json:"fixedInBuild"`
	Note         *string `json:"note"`
	// Title: an empty one goes back to « stage · code ».
	Title *string `json:"title"`
}

// apply checks c and sets it on g.
func (c Change) apply(g *Group) error {
	if !slices.Contains(Statuses, c.Status) {
		return invalid("status: one of %s", strings.Join(Statuses, ", "))
	}
	if c.Status == StatusFixed {
		if c.FixedInBuild < 1 || c.FixedInBuild > releasesdomain.MaxBuild {
			return invalid("fixedInBuild: the build that fixes it, 1 to %d", releasesdomain.MaxBuild)
		}
		g.FixedInBuild = c.FixedInBuild
	}
	if c.Note != nil {
		note := strings.TrimSpace(cleanText(*c.Note))
		if utf8.RuneCountInString(note) > MaxNote {
			return invalid("note: at most %d characters", MaxNote)
		}
		g.Note = note
	}
	if c.Title != nil {
		title := strings.TrimSpace(cleanText(*c.Title))
		if utf8.RuneCountInString(title) > MaxTitle {
			return invalid("title: at most %d characters", MaxTitle)
		}
		if title == "" {
			title = defaultTitle(g.Stage, g.Code)
		}
		g.Title = title
	}
	g.Status = c.Status
	return nil
}
