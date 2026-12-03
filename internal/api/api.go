// Package api exposes the REST API under /api/v1.
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

const maxBody = 1 << 20

// Handler serves the REST API.
type Handler struct {
	svc     *service.Service
	log     *slog.Logger
	version string
}

// New creates the API handler.
func New(svc *service.Service, log *slog.Logger, version string) *Handler {
	return &Handler{svc: svc, log: log, version: version}
}

// Register mounts routes on mux.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/meta", h.meta)
	mux.HandleFunc("GET /api/v1/tasks", h.list)
	mux.HandleFunc("POST /api/v1/tasks", h.create)
	mux.HandleFunc("GET /api/v1/tasks/{id}", h.get)
	mux.HandleFunc("PATCH /api/v1/tasks/{id}", h.update)
	mux.HandleFunc("POST /api/v1/tasks/{id}/move", h.move)
	mux.HandleFunc("POST /api/v1/tasks/{id}/notes", h.note)
	mux.HandleFunc("POST /api/v1/tasks/{id}/sessions", h.linkSession)
	mux.HandleFunc("POST /api/v1/tasks/{id}/jira-report", h.jiraReport)
	mux.HandleFunc("GET /api/v1/tasks/{id}/events", h.events)
	mux.HandleFunc("GET /api/v1/sessions/{session_id}/tasks", h.findBySession)
}

// actor reads X-Actor, then the authenticated token name, defaulting to "api".
func actor(r *http.Request) string {
	if a := strings.TrimSpace(r.Header.Get("X-Actor")); a != "" {
		return a
	}
	if p, ok := auth.PrincipalFrom(r.Context()); ok && p.Name != "" {
		return p.Name
	}
	return "api"
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.ListFilter{
		Status:  domain.Status(q.Get("status")),
		Project: q.Get("project"),
		JiraKey: q.Get("jira_key"),
		Text:    q.Get("q"),
	}
	if l := q.Get("limit"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil || n < 0 {
			h.fail(w, domain.NewValidation("invalid limit"))
			return
		}
		f.Limit = n
	}
	tasks, err := h.svc.List(r.Context(), f)
	if err != nil {
		h.fail(w, err)
		return
	}
	counts, err := h.svc.SessionCounts(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	active, err := h.svc.ActiveRunBadges(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks, "session_counts": counts, "active_runs": active})
}

func (h *Handler) meta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"version": h.version, "jira_enabled": h.svc.JiraEnabled(), "statuses": domain.Statuses})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	var in service.CreateInput
	if !h.decode(w, r, &in) {
		return
	}
	t, err := h.svc.Create(r.Context(), in, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	limit := 20
	if l := r.URL.Query().Get("events"); l != "" {
		n, err := strconv.Atoi(l)
		if err != nil {
			h.fail(w, domain.NewValidation("invalid events limit"))
			return
		}
		limit = n
	}
	d, err := h.svc.Get(r.Context(), id, limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (h *Handler) update(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in service.UpdateInput
	if !h.decode(w, r, &in) {
		return
	}
	t, err := h.svc.Update(r.Context(), id, in, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// MoveInput is the body of POST /tasks/{id}/move.
type MoveInput struct {
	Status   domain.Status `json:"status"`
	Position *float64      `json:"position,omitempty"`
	Summary  string        `json:"summary,omitempty"`
}

func (h *Handler) move(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in MoveInput
	if !h.decode(w, r, &in) {
		return
	}
	t, err := h.svc.Move(r.Context(), id, in.Status, in.Position, in.Summary, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *Handler) note(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	e, err := h.svc.Note(r.Context(), id, in.Text, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (h *Handler) linkSession(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in service.SessionInput
	if !h.decode(w, r, &in) {
		return
	}
	linked, err := h.svc.LinkSession(r.Context(), id, in, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"linked": linked})
}

func (h *Handler) jiraReport(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in struct {
		Summary string `json:"summary"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	if err := h.svc.JiraReport(r.Context(), id, in.Summary, actor(r)); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"sent": true})
}

func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	d, err := h.svc.Get(r.Context(), id, 0)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": d.Events})
}

func (h *Handler) findBySession(w http.ResponseWriter, r *http.Request) {
	tasks, err := h.svc.FindBySession(r.Context(), r.PathValue("session_id"))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (h *Handler) id(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := domain.ParseTaskKey(r.PathValue("id"))
	if err != nil {
		h.fail(w, err)
		return 0, false
	}
	return id, true
}

func (h *Handler) decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil && !errors.Is(err, io.EOF) {
		h.fail(w, domain.NewValidation("invalid JSON body: %v", err))
		return false
	}
	return true
}

// Status maps a domain error code to an HTTP status.
func Status(code string) int {
	switch code {
	case domain.CodeValidation:
		return http.StatusBadRequest
	case domain.CodeNotFound:
		return http.StatusNotFound
	case domain.CodeJiraNotConfigured, domain.CodeJiraKeyMissing:
		return http.StatusConflict
	case domain.CodeJiraRequestFailed:
		return http.StatusBadGateway
	case domain.CodeUnauthorized:
		return http.StatusUnauthorized
	case domain.CodeForbidden:
		return http.StatusForbidden
	default:
		return http.StatusInternalServerError
	}
}

func (h *Handler) fail(w http.ResponseWriter, err error) {
	code := domain.CodeOf(err)
	msg := err.Error()
	if code == domain.CodeInternal {
		h.log.Error("internal error", "err", err)
		msg = "internal error"
	}
	writeJSON(w, Status(code), map[string]any{"error": map[string]string{"code": code, "message": msg}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
