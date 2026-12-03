package diagnostics

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func validSubmission() Submission {
	return Submission{
		InstallationID: "0b7d3c2e-5f1a-4e8b-9c6d-2a4f8e1b3c5d",
		OccurredAt:     "2026-12-03T10:15:00+00:00",
		Stage:          "reach",
		Code:           "LOCAL_NETWORK_DENIED",
		Message:        "Kergui n'a pas accès au réseau local.",
		App:            App{Version: "0.3.7", Build: 38, Channel: "play"},
		Device:         Device{Platform: "android", OS: "14", Manufacturer: "OPPO", Model: "CPH2307", Locale: "fr-SN"},
		Context:        json.RawMessage(`{"url":"https://192.168.1.1","attempt":2}`),
		Journal:        "10:15:00 reach https://192.168.1.1: refused",
	}
}

func TestSubmission_CleanKeepsAValidReport(t *testing.T) {
	r, err := validSubmission().clean()
	if err != nil {
		t.Fatal(err)
	}
	if r.Stage != "reach" || r.Code != "LOCAL_NETWORK_DENIED" || r.App.Build != 38 || r.Device.Platform != "android" ||
		!r.OccurredAt.Equal(time.Date(2026, 12, 3, 10, 15, 0, 0, time.UTC)) {
		t.Fatalf("report = %+v", r)
	}
	if string(r.Context) != `{"attempt":2,"url":"https://192.168.1.1"}` {
		t.Fatalf("context = %s", r.Context)
	}
	if fingerprint(r.Device.Platform, r.Stage, r.Code) != "android/reach/LOCAL_NETWORK_DENIED" {
		t.Fatalf("fingerprint = %q", fingerprint(r.Device.Platform, r.Stage, r.Code))
	}
}

func TestSubmission_CleanScrubsTheMessageTheJournalAndTheContext(t *testing.T) {
	s := validSubmission()
	s.Message = "Box aa:bb:cc:dd:ee:ff, compte 771234567"
	s.Journal = "login password=Hunter2! sur aa:bb:cc:dd:ee:ff"
	s.Context = json.RawMessage(`{"phone":"+221771234567","password":"Hunter2!"}`)
	r, err := s.clean()
	if err != nil {
		t.Fatal(err)
	}
	if r.Message != "Box AA:BB:CC:xx:xx:xx, compte +221••••67" {
		t.Errorf("message = %q", r.Message)
	}
	if r.Journal != "login password=*** sur AA:BB:CC:xx:xx:xx" {
		t.Errorf("journal = %q", r.Journal)
	}
	if string(r.Context) != `{"password":"***","phone":"+221••••67"}` {
		t.Errorf("context = %s", r.Context)
	}
}

func TestSubmission_CleanKeepsTheJournalsRecentEnd(t *testing.T) {
	s := validSubmission()
	// A multi-byte character astride the cut: the kept end starts on a
	// character boundary.
	s.Journal = "début\n" + strings.Repeat("é", MaxJournal/2) + "\nfin"
	r, err := s.clean()
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Journal) > MaxJournal || len(r.Journal) < MaxJournal-1 || !strings.HasSuffix(r.Journal, "\nfin") ||
		strings.HasPrefix(r.Journal, "début") || !utf8.ValidString(r.Journal) {
		t.Fatalf("journal: %d bytes, starts %q, ends %q", len(r.Journal), r.Journal[:10], r.Journal[len(r.Journal)-10:])
	}
}

func TestSubmission_CleanDefaultsTheContextAndTheMessage(t *testing.T) {
	for _, raw := range []string{"", "null"} {
		s := validSubmission()
		s.Context = json.RawMessage(raw)
		s.Message = ""
		r, err := s.clean()
		if err != nil {
			t.Fatalf("context %q: %v", raw, err)
		}
		if string(r.Context) != "{}" {
			t.Errorf("context %q stored as %s, want {}", raw, r.Context)
		}
	}
}

func TestSubmission_CleanRefusesWhatIsMissingOrOutOfBounds(t *testing.T) {
	for name, change := range map[string]func(*Submission){
		"no installation id":         func(s *Submission) { s.InstallationID = "" },
		"a short installation id":    func(s *Submission) { s.InstallationID = "abc" },
		"an installation id with /":  func(s *Submission) { s.InstallationID = "0b7d3c2e/5f1a" },
		"no date":                    func(s *Submission) { s.OccurredAt = "" },
		"a date that is not RFC3339": func(s *Submission) { s.OccurredAt = "03/12/2026 10:15" },
		"an unknown stage":           func(s *Submission) { s.Stage = "wifi" },
		"no code":                    func(s *Submission) { s.Code = "" },
		"a lower-case code":          func(s *Submission) { s.Code = "local_network_denied" },
		"a code with a space":        func(s *Submission) { s.Code = "LOCAL NETWORK" },
		"a code too long":            func(s *Submission) { s.Code = strings.Repeat("A", MaxCode+1) },
		"a message too long":         func(s *Submission) { s.Message = strings.Repeat("é", MaxMessage+1) },
		"no version":                 func(s *Submission) { s.App.Version = "" },
		"a version too long":         func(s *Submission) { s.App.Version = strings.Repeat("1", 33) },
		"no build":                   func(s *Submission) { s.App.Build = 0 },
		"an unknown channel":         func(s *Submission) { s.App.Channel = "store" },
		"an unknown platform":        func(s *Submission) { s.Device.Platform = "windows" },
		"a model too long":           func(s *Submission) { s.Device.Model = strings.Repeat("m", MaxDeviceField+1) },
		"a context that is a list":   func(s *Submission) { s.Context = json.RawMessage(`["a"]`) },
		"a context that is text":     func(s *Submission) { s.Context = json.RawMessage(`"a"`) },
		"a context too large": func(s *Submission) {
			s.Context = json.RawMessage(`{"a":"` + strings.Repeat("x", MaxContext) + `"}`)
		},
	} {
		s := validSubmission()
		change(&s)
		if _, err := s.clean(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestSubmission_CleanAcceptsEveryStageChannelAndPlatform(t *testing.T) {
	for _, stage := range Stages {
		for _, channel := range Channels {
			for _, platform := range Platforms {
				s := validSubmission()
				s.Stage, s.App.Channel, s.Device.Platform = stage, channel, platform
				if _, err := s.clean(); err != nil {
					t.Errorf("%s %s %s: %v", stage, channel, platform, err)
				}
			}
		}
	}
	if len(Stages) != 10 {
		t.Errorf("stages = %v", Stages)
	}
}

func TestGroup_AReportOfTheFixedBuildOrLaterSendsAFixedGroupBackToNew(t *testing.T) {
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	fixed := func() Group {
		g := newGroup("android", "reach", "LOCAL_NETWORK_DENIED", 38, at)
		g.Status, g.FixedInBuild = StatusFixed, 40
		return g
	}
	for build, want := range map[int64]string{39: StatusFixed, 40: StatusNew, 41: StatusNew} {
		g := fixed()
		regressed := g.absorb(build, at.Add(time.Hour))
		if g.Status != want || regressed != (want == StatusNew) {
			t.Errorf("build %d: status %s, regressed %v; want %s", build, g.Status, regressed, want)
		}
		if g.FixedInBuild != 40 {
			t.Errorf("build %d: fixed in %d, want 40 kept", build, g.FixedInBuild)
		}
	}
	for _, status := range []string{StatusNew, StatusFixing, StatusIgnored} {
		g := newGroup("android", "reach", "LOCAL_NETWORK_DENIED", 38, at)
		g.Status = status
		if g.absorb(41, at) || g.Status != status {
			t.Errorf("a %s group became %s", status, g.Status)
		}
	}
}

func TestGroup_AbsorbCountsTheReportAndItsBuild(t *testing.T) {
	at := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	g := newGroup("ios", "tls", "PIN_MISMATCH", 38, at)
	if g.Title != "tls · PIN_MISMATCH" || g.Status != StatusNew || g.Reports != 1 || g.MinBuild != 38 || g.MaxBuild != 38 ||
		!g.FirstSeen.Equal(at) || !g.LastSeen.Equal(at) || g.Fingerprint != "ios/tls/PIN_MISMATCH" {
		t.Fatalf("new group = %+v", g)
	}
	g.absorb(36, at.Add(time.Hour))
	g.absorb(41, at.Add(2*time.Hour))
	if g.Reports != 3 || g.MinBuild != 36 || g.MaxBuild != 41 || !g.FirstSeen.Equal(at) || !g.LastSeen.Equal(at.Add(2*time.Hour)) {
		t.Fatalf("group = %+v", g)
	}
}
