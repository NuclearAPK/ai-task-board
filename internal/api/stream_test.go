package api

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/service"
)

// AC-C2 (server side): new run events and state changes arrive on the stream.
func TestTaskStream(t *testing.T) {
	ctx := context.Background()
	e := newRunnerEnv(t)
	streamPoll = 20 * time.Millisecond

	task, _ := e.svc.Create(ctx, service.CreateInput{Title: "s", RepoPath: "C:/repo"}, "me")
	setHarness(t, e.svc, task.ID, domain.HarnessCodex)
	run, _ := e.svc.QueueRun(ctx, task.ID, "", service.RunOptions{}, "me")

	sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(sctx, "GET", e.srv.URL+"/api/v1/tasks/TB-1/stream", nil)
	req.Header.Set("Authorization", "Bearer "+e.write)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatal(resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	lines := make(chan string, 100)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	wait := func(want string) {
		t.Helper()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream closed before %q", want)
				}
				if strings.Contains(l, want) {
					return
				}
			case <-sctx.Done():
				t.Fatalf("timeout waiting for %q", want)
			}
		}
	}
	wait(`"status":"queued"`)

	if _, err := e.svc.Claim(ctx, "ws", []domain.Harness{domain.HarnessCodex}); err != nil {
		t.Fatal(err)
	}
	_, _ = e.svc.AppendRunEvents(ctx, run.ID, "ws", []domain.RunEvent{{Seq: 1, Kind: domain.RunEventAgentText, Payload: map[string]any{"text": "streamed hello"}}})
	wait("streamed hello")
	_ = e.svc.FinishRun(ctx, run.ID, "ws", service.FinishInput{State: domain.RunDone, Summary: "streamed done"})
	wait(`"summary":"streamed done"`)
}
