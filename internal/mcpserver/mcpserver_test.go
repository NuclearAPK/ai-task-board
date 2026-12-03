package mcpserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

func connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "tb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	srv := New(service.New(st), "test")
	ct, stt := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, stt, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (map[string]any, bool, string) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	var out map[string]any
	if res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
	}
	return out, res.IsError, text
}

func TestToolsListed(t *testing.T) {
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"task_create": true, "task_get": true, "task_list": true, "task_update": true, "task_move": true,
		"task_note": true, "task_link_session": true, "task_find_by_session": true, "task_jira_report": true}
	for _, tool := range res.Tools {
		delete(want, tool.Name)
	}
	if len(want) != 0 {
		t.Fatalf("missing tools: %v", want)
	}
}

// AC-1, AC-2, AC-3 via MCP.
func TestSessionWorkflow(t *testing.T) {
	cs := connect(t)
	out, isErr, text := call(t, cs, "task_create", map[string]any{
		"title":   "MCP task",
		"session": map[string]any{"harness": "claude-code", "session_id": "cc-1"},
	})
	if isErr {
		t.Fatal(text)
	}
	task := out["task"].(map[string]any)
	if task["key"] != "TB-1" || task["status"] != "backlog" {
		t.Fatalf("%v", task)
	}

	if _, isErr, text := call(t, cs, "task_link_session", map[string]any{
		"task": "TB-1", "session": map[string]any{"harness": "codex", "session_id": "cx-1"},
	}); isErr {
		t.Fatal(text)
	}

	found, _, _ := call(t, cs, "task_find_by_session", map[string]any{"session_id": "cx-1"})
	if len(found["tasks"].([]any)) != 1 {
		t.Fatalf("%v", found)
	}

	if _, isErr, text := call(t, cs, "task_move", map[string]any{"task": "TB-1", "status": "in_progress"}); isErr {
		t.Fatal(text)
	}
	if _, isErr, text := call(t, cs, "task_note", map[string]any{"task": "TB-1", "text": "halfway"}); isErr {
		t.Fatal(text)
	}

	d, _, _ := call(t, cs, "task_get", map[string]any{"task": "TB-1", "events": -1})
	if len(d["sessions"].([]any)) != 2 || len(d["events"].([]any)) != 5 {
		t.Fatalf("sessions/events: %v", d)
	}
	harnesses := map[string]bool{}
	for _, s := range d["sessions"].([]any) {
		harnesses[s.(map[string]any)["harness"].(string)] = true
	}
	if !harnesses["claude-code"] || !harnesses["codex"] {
		t.Fatalf("%v", harnesses)
	}
}

// AC-C3
func TestMoveRequiresSummary(t *testing.T) {
	cs := connect(t)
	call(t, cs, "task_create", map[string]any{"title": "x"})
	if _, isErr, text := call(t, cs, "task_move", map[string]any{"task": "TB-1", "status": "done"}); !isErr || !strings.Contains(text, "validation_error") {
		t.Fatalf("done without summary must fail: %q", text)
	}
	out, isErr, text := call(t, cs, "task_move", map[string]any{"task": "TB-1", "status": "done", "summary": "shipped"})
	if isErr || out["task"].(map[string]any)["summary"] != "shipped" {
		t.Fatal(text, out)
	}
	if _, isErr, _ := call(t, cs, "task_move", map[string]any{"task": "TB-1", "status": "in_progress"}); isErr {
		t.Fatal("in_progress needs no summary")
	}
}

func TestToolErrors(t *testing.T) {
	cs := connect(t)
	if _, isErr, text := call(t, cs, "task_create", map[string]any{"title": "x", "jira_key": "bad"}); !isErr || !strings.Contains(text, "validation_error") {
		t.Fatalf("want validation error, got %v %q", isErr, text)
	}
	if _, isErr, text := call(t, cs, "task_get", map[string]any{"task": "TB-9"}); !isErr || !strings.Contains(text, "not_found") {
		t.Fatalf("want not_found, got %q", text)
	}
	// AC-7
	call(t, cs, "task_create", map[string]any{"title": "x", "jira_key": "ABC-1"})
	if _, isErr, text := call(t, cs, "task_jira_report", map[string]any{"task": "TB-1", "summary": "done"}); !isErr || !strings.Contains(text, "jira_not_configured") {
		t.Fatalf("want jira_not_configured, got %q", text)
	}
}
