package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
)

// ClaimWait is the long-poll limit for claim (spec §6.2).
var ClaimWait = 30 * time.Second

// claimPoll is how often a waiting claim re-checks the queue.
var claimPoll = 500 * time.Millisecond

// RegisterRunner mounts runner endpoints. The auth guard admits only runner
// tokens to /api/v1/runner/*.
func (h *Handler) RegisterRunner(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/runner/register", h.runnerRegister)
	mux.HandleFunc("POST /api/v1/runner/claim", h.runnerClaim)
	mux.HandleFunc("POST /api/v1/runner/runs/{run}/heartbeat", h.runnerHeartbeat)
	mux.HandleFunc("POST /api/v1/runner/runs/{run}/events", h.runnerEvents)
	mux.HandleFunc("POST /api/v1/runner/runs/{run}/finish", h.runnerFinish)
	mux.HandleFunc("POST /api/v1/runner/tasks/{id}/events", h.runnerTaskEvent)
}

func (h *Handler) runnerTaskEvent(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	var in struct {
		Kind    domain.EventKind `json:"kind"`
		Payload map[string]any   `json:"payload"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	if err := h.svc.RunnerTaskEvent(r.Context(), id, name, in.Kind, in.Payload); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func runnerName(r *http.Request) (string, bool) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok || p.Scope != domain.ScopeRunner || p.Name == "" {
		return "", false
	}
	return p.Name, true
}

func (h *Handler) runnerFrom(w http.ResponseWriter, r *http.Request) (string, bool) {
	name, ok := runnerName(r)
	if !ok {
		h.fail(w, domain.ErrForbidden)
	}
	return name, ok
}

func runID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("run"), 10, 64)
	if err != nil || id <= 0 {
		return 0, domain.NewValidation("invalid run id")
	}
	return id, nil
}

func (h *Handler) runnerRegister(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	var in domain.RunnerInfo
	if !h.decode(w, r, &in) {
		return
	}
	in.Name = name // the token decides the runner name
	if err := h.svc.RegisterRunner(r.Context(), in); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "name": name, "lease_seconds": int(service.LeaseDuration.Seconds())})
}

func (h *Handler) runnerClaim(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	var in struct {
		Harnesses []domain.Harness `json:"harnesses"`
		WaitMS    int              `json:"wait_ms,omitempty"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	for _, hn := range in.Harnesses {
		if !hn.Valid() {
			h.fail(w, domain.NewValidation("unknown harness %q", hn))
			return
		}
	}
	wait := ClaimWait
	if in.WaitMS > 0 && time.Duration(in.WaitMS)*time.Millisecond < wait {
		wait = time.Duration(in.WaitMS) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(r.Context(), wait)
	defer cancel()
	for {
		res, err := h.svc.Claim(r.Context(), name, in.Harnesses)
		if err != nil {
			h.fail(w, err)
			return
		}
		if res != nil {
			writeJSON(w, http.StatusOK, res)
			return
		}
		select {
		case <-ctx.Done():
			w.WriteHeader(http.StatusNoContent)
			return
		case <-time.After(claimPoll):
		}
	}
}

func (h *Handler) runnerHeartbeat(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	id, err := runID(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	stop, err := h.svc.Heartbeat(r.Context(), id, name)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"stop": stop})
}

func (h *Handler) runnerEvents(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	id, err := runID(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	var in struct {
		Events []domain.RunEvent `json:"events"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	n, err := h.svc.AppendRunEvents(r.Context(), id, name, in.Events)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"stored": n})
}

func (h *Handler) runnerFinish(w http.ResponseWriter, r *http.Request) {
	name, ok := h.runnerFrom(w, r)
	if !ok {
		return
	}
	id, err := runID(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	var in service.FinishInput
	if !h.decode(w, r, &in) {
		return
	}
	if err := h.svc.FinishRun(r.Context(), id, name, in); err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
