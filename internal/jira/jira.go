// Package jira posts comments to Jira Server / Data Center via REST API v2.
package jira

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// Client is a minimal Jira REST client authenticated with a personal access token.
type Client struct {
	baseURL string
	token   string // never include in errors or logs
	http    *http.Client
}

// New creates a client. baseURL is like https://jira.example.com.
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: 10 * time.Second},
	}
}

// AddComment posts body as a comment to issueKey.
func (c *Client) AddComment(ctx context.Context, issueKey, body string) error {
	if err := domain.ValidateJiraKey(issueKey); err != nil || issueKey == "" {
		return fmt.Errorf("invalid issue key %q", issueKey)
	}
	payload, err := json.Marshal(map[string]string{"body": body})
	if err != nil {
		return err
	}
	endpoint := c.baseURL + "/rest/api/2/issue/" + url.PathEscape(issueKey) + "/comment"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return c.redact(fmt.Errorf("jira: build request: %w", err))
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return c.redact(fmt.Errorf("jira: request failed: %w", err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return c.redact(fmt.Errorf("jira: %s: %s", resp.Status, strings.TrimSpace(errorMessages(snippet))))
}

// redact removes the token from an error message (AC-9).
func (c *Client) redact(err error) error {
	if c.token == "" || !strings.Contains(err.Error(), c.token) {
		return err
	}
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), c.token, "[REDACTED]"))
}

// errorMessages extracts Jira's errorMessages/errors, falling back to raw text.
func errorMessages(b []byte) string {
	var e struct {
		ErrorMessages []string          `json:"errorMessages"`
		Errors        map[string]string `json:"errors"`
	}
	if json.Unmarshal(b, &e) == nil && (len(e.ErrorMessages) > 0 || len(e.Errors) > 0) {
		parts := append([]string{}, e.ErrorMessages...)
		for k, v := range e.Errors {
			parts = append(parts, k+": "+v)
		}
		return strings.Join(parts, "; ")
	}
	return string(b)
}

// BuildComment renders the "what was done" comment in Jira wiki markup (spec §7).
func BuildComment(summary string, t domain.Task, sessions []domain.SessionLink) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*Done* (%s):\n\n%s\n", t.Key, strings.TrimSpace(summary))
	if t.Branch != "" {
		fmt.Fprintf(&b, "\n*Branch:* {{%s}}\n", t.Branch)
	}
	if len(sessions) > 0 {
		b.WriteString("\n*Sessions:*\n")
		for _, s := range sessions {
			line := s.Harness + " " + s.SessionID
			if s.Title != "" {
				line += " — " + s.Title
			}
			if s.URL != "" {
				line += " [link|" + s.URL + "]"
			}
			b.WriteString("* " + line + "\n")
		}
	}
	b.WriteString("\n_Posted by ai-task-board._")
	return b.String()
}
