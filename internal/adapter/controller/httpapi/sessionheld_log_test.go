package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Cheikh-Nakamoto/Kergui-Fibre-Manager/internal/domain"
)

type heldLog struct {
	mu  sync.Mutex
	got []string
}

func (l *heldLog) add(lv, f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, lv+": "+fmt.Sprintf(f, a...))
}
func (l *heldLog) Debugf(f string, a ...any) { l.add("debug", f, a...) }
func (l *heldLog) Infof(f string, a ...any)  { l.add("info", f, a...) }
func (l *heldLog) Warnf(f string, a ...any)  { l.add("warn", f, a...) }
func (l *heldLog) Errorf(f string, a ...any) { l.add("error", f, a...) }

// Issue #158: a box held by the owner (the relay yields) answers 503 but is
// not an error in the journal.
func TestSessionHeldIsNotLoggedAsAnError(t *testing.T) {
	log := &heldLog{}
	s := &Server{svc: Services{Logger: log}}
	h := s.logRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		s.writeErr(w, domain.ErrSessionHeld)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/devices", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	for _, l := range log.got {
		if strings.HasPrefix(l, "error") {
			t.Fatalf("logged %q", l)
		}
	}
}
