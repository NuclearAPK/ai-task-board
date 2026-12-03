package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// streamPoll is how often the stream checks for changes. A single-user board
// polls SQLite cheaply; this keeps every writer (runner, reaper, MCP) covered.
var streamPoll = time.Second

// streamKeepAlive sends a comment so proxies keep the connection open.
var streamKeepAlive = 15 * time.Second

// RegisterStream mounts the task stream (spec 0002 §7, AC-C2).
func (h *Handler) RegisterStream(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/tasks/{id}/stream", h.stream)
}

// stream sends Server-Sent Events:
//
//	event: task       data: {task, runs}        when the task or its runs change
//	event: run_event  data: RunEvent            for every new event of any run
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	id, ok := h.id(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		h.fail(w, fmt.Errorf("streaming unsupported"))
		return
	}
	ctx := r.Context()
	if _, err := h.svc.Get(ctx, id, 1); err != nil {
		h.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Clients reconnect with ?after_run=<id>&after_seq=<seq> to skip what they have.
	lastSeq := map[int64]int64{}
	if runID, _ := parseInt(r.URL.Query().Get("after_run")); runID > 0 {
		lastSeq[runID], _ = parseInt(r.URL.Query().Get("after_seq"))
	}
	var lastStamp string
	keepAlive := time.NewTicker(streamKeepAlive)
	defer keepAlive.Stop()
	poll := time.NewTicker(streamPoll)
	defer poll.Stop()

	for {
		d, err := h.svc.Get(ctx, id, 1)
		if err != nil {
			return
		}
		runs, err := h.svc.Runs(ctx, id)
		if err != nil {
			return
		}
		if stamp := streamStamp(d.Task, runs); stamp != lastStamp {
			lastStamp = stamp
			if !send("task", map[string]any{"task": d.Task, "runs": runs}) {
				return
			}
		}
		for _, run := range runs {
			after, seen := lastSeq[run.ID]
			if !seen && run.State.Terminal() && len(lastSeq) > 0 {
				// Old finished runs are loaded by the client over REST.
				continue
			}
			events, err := h.svc.RunEvents(ctx, run.ID, after, 500)
			if err != nil {
				return
			}
			for _, ev := range events {
				if !send("run_event", ev) {
					return
				}
				lastSeq[run.ID] = ev.Seq
			}
			if _, ok := lastSeq[run.ID]; !ok {
				lastSeq[run.ID] = 0
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case <-poll.C:
		}
	}
}

func streamStamp(t domain.Task, runs []domain.Run) string {
	s := t.UpdatedAt.Format(time.RFC3339Nano) + string(t.Status)
	for _, r := range runs {
		s += fmt.Sprintf("|%d:%s:%t", r.ID, r.State, r.StopRequested)
	}
	return s
}

func parseInt(s string) (int64, error) {
	var n int64
	_, err := fmt.Sscan(s, &n)
	return n, err
}
