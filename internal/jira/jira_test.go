package jira

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

const token = "s3cr3t-token-value"

func TestAddCommentOK(t *testing.T) {
	var gotAuth, gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		b, _ := io.ReadAll(r.Body)
		var p map[string]string
		_ = json.Unmarshal(b, &p)
		gotBody = p["body"]
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	c := New(srv.URL+"/", token)
	if err := c.AddComment(context.Background(), "ABC-123", "hello"); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer "+token || gotPath != "/rest/api/2/issue/ABC-123/comment" || gotBody != "hello" {
		t.Fatalf("auth=%q path=%q body=%q", gotAuth, gotPath, gotBody)
	}
}

func TestAddCommentErrorRedactsToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errorMessages":["token ` + token + ` has no permission"]}`))
	}))
	defer srv.Close()

	err := New(srv.URL, token).AddComment(context.Background(), "ABC-1", "x")
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("token leaked: %v", err)
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("unexpected message: %v", err)
	}
}

func TestAddCommentNetworkError(t *testing.T) {
	err := New("http://127.0.0.1:1", token).AddComment(context.Background(), "ABC-1", "x")
	if err == nil || strings.Contains(err.Error(), token) {
		t.Fatalf("err=%v", err)
	}
}

func TestAddCommentRejectsBadKey(t *testing.T) {
	if err := New("http://x", token).AddComment(context.Background(), "../admin", "x"); err == nil {
		t.Fatal("want error")
	}
}

func TestBuildComment(t *testing.T) {
	task := domain.Task{Key: "TB-3", Branch: "feature/x"}
	ls := []domain.SessionLink{{Harness: "claude-code", SessionID: "s1", Title: "impl"}, {Harness: "codex", SessionID: "s2", URL: "https://example.com/s2"}}
	got := BuildComment(" implemented X ", task, ls)
	for _, want := range []string{"TB-3", "implemented X", "{{feature/x}}", "claude-code s1 — impl", "codex s2 [link|https://example.com/s2]"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(BuildComment("x", domain.Task{Key: "TB-1"}, nil), "Branch") {
		t.Error("branch line without branch")
	}
}
