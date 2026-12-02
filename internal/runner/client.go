package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// Client talks to the board's runner endpoints with a runner token.
type Client struct {
	base  string
	token string
	http  *http.Client
}

// NewClient creates a board client.
func NewClient(base, token string) *Client {
	return &Client{base: base, token: token, http: &http.Client{Timeout: 60 * time.Second}}
}

// ClaimResult mirrors the board's claim response.
type ClaimResult struct {
	Run  domain.Run  `json:"run"`
	Task domain.Task `json:"task"`
}

// FinishInput mirrors the board's finish request.
type FinishInput struct {
	State          domain.RunState `json:"state"`
	Reason         string          `json:"reason,omitempty"`
	Summary        string          `json:"summary,omitempty"`
	AgentSessionID string          `json:"agent_session_id,omitempty"`
	CostUSD        *float64        `json:"cost_usd,omitempty"`
}

// APIError is a non-2xx board response.
type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("board: %d %s: %s", e.Status, e.Code, e.Message)
}

func (c *Client) do(ctx context.Context, path string, in, out any) (int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, nil
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&e)
		return resp.StatusCode, &APIError{Status: resp.StatusCode, Code: e.Error.Code, Message: e.Error.Message}
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

// Register announces the runner.
func (c *Client) Register(ctx context.Context, info domain.RunnerInfo) error {
	_, err := c.do(ctx, "/api/v1/runner/register", info, nil)
	return err
}

// Claim long-polls for a run; it returns nil when nothing is queued.
func (c *Client) Claim(ctx context.Context, harnesses []domain.Harness, wait time.Duration) (*ClaimResult, error) {
	var res ClaimResult
	code, err := c.do(ctx, "/api/v1/runner/claim", map[string]any{"harnesses": harnesses, "wait_ms": wait.Milliseconds()}, &res)
	if err != nil || code == http.StatusNoContent {
		return nil, err
	}
	return &res, nil
}

// Heartbeat extends the lease and returns whether the user asked to stop.
func (c *Client) Heartbeat(ctx context.Context, runID int64) (bool, error) {
	var out struct {
		Stop bool `json:"stop"`
	}
	_, err := c.do(ctx, "/api/v1/runner/runs/"+strconv.FormatInt(runID, 10)+"/heartbeat", nil, &out)
	return out.Stop, err
}

// Events sends a batch of run events.
func (c *Client) Events(ctx context.Context, runID int64, events []domain.RunEvent) error {
	_, err := c.do(ctx, "/api/v1/runner/runs/"+strconv.FormatInt(runID, 10)+"/events", map[string]any{"events": events}, nil)
	return err
}

// Finish reports the final state of a run.
func (c *Client) Finish(ctx context.Context, runID int64, in FinishInput) error {
	_, err := c.do(ctx, "/api/v1/runner/runs/"+strconv.FormatInt(runID, 10)+"/finish", in, nil)
	return err
}

// TaskEvent reports worktree cleanup on a task.
func (c *Client) TaskEvent(ctx context.Context, taskKey, kind string, payload map[string]any) error {
	_, err := c.do(ctx, "/api/v1/runner/tasks/"+taskKey+"/events", map[string]any{"kind": kind, "payload": payload}, nil)
	return err
}
