package api

import (
	"net/http"
	"strconv"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
)

// RegisterRuns mounts task run endpoints (spec 0002 §7).
func (h *Handler) RegisterRuns(mux *http.ServeMux) {
	mux.HandleFunc("PATCH /api/v1/tasks/{id}/run-settings", h.runSettings)
	mux.HandleFunc("POST /api/v1/tasks/{id}/run", h.runTask)
	mux.HandleFunc("POST /api/v1/tasks/{id}/switch", h.switchHarness)
	mux.HandleFunc("POST /api/v1/tasks/{id}/stop", h.stopTask)
	mux.HandleFunc("GET /api/v1/tasks/{id}/runs", h.listRuns)
	mux.HandleFunc("GET /api/v1/runs/{run}/events", h.runEvents)
	mux.HandleFunc("GET /api/v1/runners", h.listRunners)
}

func (h *Handler) runSettings(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in service.RunSettings
	if !h.decode(w, r, &in) {
		return
	}
	t, err := h.svc.SetRunSettings(r.Context(), id, in, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (h *Handler) runTask(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in struct {
		Message string `json:"message"`
		service.RunOptions
	}
	if !h.decode(w, r, &in) {
		return
	}
	run, err := h.svc.QueueRun(r.Context(), id, in.Message, in.RunOptions, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (h *Handler) switchHarness(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in struct {
		Harness domain.Harness `json:"harness"`
		Message string         `json:"message"`
		service.SwitchOptions
	}
	if !h.decode(w, r, &in) {
		return
	}
	run, err := h.svc.SwitchHarness(r.Context(), id, in.Harness, in.Message, in.SwitchOptions, actor(r))
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

func (h *Handler) stopTask(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	if err := h.svc.StopRun(r.Context(), id, actor(r)); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	runs, err := h.svc.Runs(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (h *Handler) runEvents(w http.ResponseWriter, r *http.Request) {
	id, err := runID(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := h.svc.RunEvents(r.Context(), id, after, limit)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *Handler) listRunners(w http.ResponseWriter, r *http.Request) {
	list, err := h.svc.Runners(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"runners": list})
}
