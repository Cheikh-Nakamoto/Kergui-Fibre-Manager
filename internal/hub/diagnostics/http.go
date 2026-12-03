package diagnostics

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	kernelauth "github.com/agile-factory/kernel/kernel/auth"
	kernelerrors "github.com/agile-factory/kernel/kernel/errors"
	"github.com/agile-factory/kernel/kernel/response"
)

// Error codes the app and the back-office read.
const (
	CodeInvalid       = "REPORT_INVALID"
	CodeRateLimited   = "REPORT_RATE_LIMITED"
	CodeGroupInvalid  = "ERROR_GROUP_INVALID"
	CodeGroupNotFound = "ERROR_GROUP_NOT_FOUND"
)

// RegisterPublicRoutes mounts the app's route, outside the kernel's JWT.
func (m *Module) RegisterPublicRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /diagnostics/v1/reports", m.report)
}

// RegisterRoutes mounts the back-office routes, behind the JWT middleware.
func (m *Module) RegisterRoutes(mux *http.ServeMux) {
	const p = "/api/v1/admin/diagnostics/groups"
	mux.HandleFunc("GET "+p, guard(m.groups))
	mux.HandleFunc("GET "+p+"/{id}", guard(m.detail))
	mux.HandleFunc("POST "+p+"/{id}/status", guard(m.status))
}

// guard lets platform administrators through, and nobody else.
func guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if kernelauth.UserIDFromContext(r.Context()) == "" {
			response.Error(w, kernelerrors.Unauthorized("authentication required"))
			return
		}
		if !kernelauth.IsPlatformAdmin(r.Context()) {
			response.Error(w, kernelerrors.Forbidden("platform administrators only"))
			return
		}
		next(w, r)
	}
}

func reason(err error) string { return strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": ") }

// --- the app ------------------------------------------------------------------

type reportResponse struct {
	ID    string `json:"id"`
	Group string `json:"group"`
}

// report takes one report from the app: 202 with its id and its group.
func (m *Module) report(w http.ResponseWriter, r *http.Request) {
	var s Submission
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBody)).Decode(&s); err != nil {
		response.Error(w, kernelerrors.New(CodeInvalid, "a JSON report of at most 96 KiB", http.StatusBadRequest, err))
		return
	}
	var account string
	if m.cfg.Account != nil {
		account = m.cfg.Account(r)
	}
	rep, g, err := m.Submit(r.Context(), s, account)
	switch {
	case err == nil:
		response.JSON(w, http.StatusAccepted, reportResponse{ID: rep.ID, Group: g.ID})
	case errors.Is(err, ErrInvalid):
		response.Error(w, kernelerrors.New(CodeInvalid, reason(err), http.StatusBadRequest, err))
	case errors.Is(err, ErrRateLimited):
		response.Error(w, kernelerrors.New(CodeRateLimited, "too many reports from this installation today", http.StatusTooManyRequests, err))
	default:
		response.Error(w, kernelerrors.WrapDBError(err))
	}
}

// --- the back-office -----------------------------------------------------------

func fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		response.Error(w, kernelerrors.New(CodeGroupInvalid, reason(err), http.StatusBadRequest, err))
	case errors.Is(err, ErrNotFound):
		response.Error(w, kernelerrors.New(CodeGroupNotFound, "no such error group", http.StatusNotFound, err))
	default:
		response.Error(w, kernelerrors.WrapDBError(err))
	}
}

func (m *Module) groups(w http.ResponseWriter, r *http.Request) {
	list, err := m.Groups(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]any{"groups": list})
}

func (m *Module) detail(w http.ResponseWriter, r *http.Request) {
	g, reports, err := m.Group(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, http.StatusOK, map[string]any{"group": g, "reports": reports})
}

func (m *Module) status(w http.ResponseWriter, r *http.Request) {
	var c Change
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&c); err != nil {
		response.Error(w, kernelerrors.New(CodeGroupInvalid, "invalid JSON body", http.StatusBadRequest, err))
		return
	}
	g, err := m.SetStatus(r.Context(), r.PathValue("id"), c)
	if err != nil {
		fail(w, err)
		return
	}
	response.JSON(w, http.StatusOK, g)
}
