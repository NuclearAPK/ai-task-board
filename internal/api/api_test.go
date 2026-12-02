package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

func newServer(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	mux := http.NewServeMux()
	New(service.New(st), slog.New(slog.NewTextHandler(io.Discard, nil)), "test").Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, srv *httptest.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
	req.Header.Set("X-Actor", "test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	s, _ := e["code"].(string)
	return s
}

func TestFlow(t *testing.T) {
	srv := newServer(t)

	code, task := do(t, srv, "POST", "/api/v1/tasks", `{"title":"REST","session":{"harness":"codex","session_id":"s1"}}`)
	if code != 201 || task["key"] != "TB-1" {
		t.Fatalf("create %d %v", code, task)
	}

	code, _ = do(t, srv, "PATCH", "/api/v1/tasks/TB-1", `{"branch":"feat/rest"}`)
	if code != 200 {
		t.Fatalf("patch %d", code)
	}
	code, moved := do(t, srv, "POST", "/api/v1/tasks/1/move", `{"status":"done"}`)
	if code != 200 || moved["closed_at"] == nil {
		t.Fatalf("move %d %v", code, moved)
	}
	if code, _ := do(t, srv, "POST", "/api/v1/tasks/1/notes", `{"text":"hi"}`); code != 201 {
		t.Fatalf("note %d", code)
	}
	code, linked := do(t, srv, "POST", "/api/v1/tasks/1/sessions", `{"harness":"claude-code","session_id":"s2"}`)
	if code != 200 || linked["linked"] != true {
		t.Fatalf("link %d %v", code, linked)
	}

	code, d := do(t, srv, "GET", "/api/v1/tasks/TB-1", "")
	if code != 200 || len(d["sessions"].([]any)) != 2 || d["branch"] != "feat/rest" {
		t.Fatalf("get %d %v", code, d)
	}
	_, ev := do(t, srv, "GET", "/api/v1/tasks/1/events", "")
	if len(ev["events"].([]any)) != 6 {
		t.Fatalf("events %v", ev)
	}
	_, found := do(t, srv, "GET", "/api/v1/sessions/s2/tasks", "")
	if len(found["tasks"].([]any)) != 1 {
		t.Fatalf("find %v", found)
	}
	_, list := do(t, srv, "GET", "/api/v1/tasks?status=done", "")
	if len(list["tasks"].([]any)) != 1 || list["session_counts"].(map[string]any)["1"] != float64(2) {
		t.Fatalf("list %v", list)
	}
	_, meta := do(t, srv, "GET", "/api/v1/meta", "")
	if meta["jira_enabled"] != false || meta["version"] != "test" {
		t.Fatalf("meta %v", meta)
	}
}

// AC-11 via REST, AC-7 via REST.
func TestErrors(t *testing.T) {
	srv := newServer(t)
	cases := []struct {
		method, path, body string
		status             int
		code               string
	}{
		{"POST", "/api/v1/tasks", `{"title":""}`, 400, "validation_error"},
		{"POST", "/api/v1/tasks", `{"title":"x","jira_key":"bad"}`, 400, "validation_error"},
		{"POST", "/api/v1/tasks", `{"title":"x","unknown":1}`, 400, "validation_error"},
		{"POST", "/api/v1/tasks", `{bad json`, 400, "validation_error"},
		{"GET", "/api/v1/tasks/TB-x", "", 400, "validation_error"},
		{"GET", "/api/v1/tasks/42", "", 404, "not_found"},
		{"GET", "/api/v1/tasks?status=nope", "", 400, "validation_error"},
	}
	for _, c := range cases {
		code, body := do(t, srv, c.method, c.path, c.body)
		if code != c.status || errCode(body) != c.code {
			t.Errorf("%s %s: %d %v", c.method, c.path, code, body)
		}
	}
	_, list := do(t, srv, "GET", "/api/v1/tasks", "")
	if len(list["tasks"].([]any)) != 0 {
		t.Fatal("invalid requests must not create tasks")
	}

	do(t, srv, "POST", "/api/v1/tasks", `{"title":"x","jira_key":"ABC-1"}`)
	code, body := do(t, srv, "POST", "/api/v1/tasks/1/jira-report", `{"summary":"done"}`)
	if code != 409 || errCode(body) != "jira_not_configured" {
		t.Fatalf("jira %d %v", code, body)
	}
}
