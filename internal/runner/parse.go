package runner

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// MaxPayload is the per-event payload limit (spec §6.6).
const MaxPayload = 16 * 1024

// FeedItem is one parsed event before it gets a sequence number.
type FeedItem struct {
	Kind    string
	Payload map[string]any
}

// Parser turns a harness JSON stream into feed items and an outcome.
type Parser interface {
	// Feed parses one line of output. Non-JSON lines are ignored.
	Feed(line []byte) []FeedItem
	// Outcome returns what is known after the stream ended.
	Outcome() Outcome
}

// NewParser returns the parser for a harness.
func NewParser(h domain.Harness) (Parser, error) {
	switch h {
	case domain.HarnessClaude:
		return &claudeParser{}, nil
	case domain.HarnessCodex:
		return &codexParser{}, nil
	case domain.HarnessDeepSeek:
		return &dshParser{}, nil
	}
	return nil, fmt.Errorf("unsupported harness %q", h)
}

func clip(s string) string {
	if len(s) <= MaxPayload {
		return s
	}
	return s[:MaxPayload] + "\n…[truncated]"
}

func short(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return clip(string(b))
}

// --- claude-code: --output-format stream-json --verbose ---

type claudeParser struct {
	out      Outcome
	lastText string
}

func (p *claudeParser) Feed(line []byte) []FeedItem {
	var ev struct {
		Type      string          `json:"type"`
		Subtype   string          `json:"subtype"`
		SessionID string          `json:"session_id"`
		Message   json.RawMessage `json:"message"`
		Result    string          `json:"result"`
		IsError   bool            `json:"is_error"`
		Cost      *float64        `json:"total_cost_usd"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	if ev.SessionID != "" {
		p.out.SessionID = ev.SessionID
	}
	switch ev.Type {
	case "assistant", "user":
		var msg struct {
			Content []struct {
				Type      string          `json:"type"`
				Text      string          `json:"text"`
				Name      string          `json:"name"`
				ID        string          `json:"id"`
				Input     json.RawMessage `json:"input"`
				ToolUseID string          `json:"tool_use_id"`
				Content   json.RawMessage `json:"content"`
				IsError   bool            `json:"is_error"`
			} `json:"content"`
		}
		if json.Unmarshal(ev.Message, &msg) != nil {
			return nil
		}
		var items []FeedItem
		for _, c := range msg.Content {
			switch c.Type {
			case "text":
				if strings.TrimSpace(c.Text) == "" {
					continue
				}
				p.lastText = c.Text
				items = append(items, FeedItem{domain.RunEventAgentText, map[string]any{"text": clip(c.Text)}})
			case "tool_use":
				var input any
				_ = json.Unmarshal(c.Input, &input)
				items = append(items, FeedItem{domain.RunEventToolCall, map[string]any{"id": c.ID, "tool": c.Name, "input": short(input)}})
				if path := filePath(input); path != "" && (c.Name == "Edit" || c.Name == "Write" || c.Name == "MultiEdit" || c.Name == "NotebookEdit") {
					items = append(items, FeedItem{domain.RunEventFileChange, map[string]any{"path": path, "tool": c.Name}})
				}
			case "tool_result":
				items = append(items, FeedItem{domain.RunEventToolResult, map[string]any{"id": c.ToolUseID, "output": clip(toolOutput(c.Content)), "is_error": c.IsError}})
			}
		}
		return items
	case "result":
		p.out.FinalText, p.out.IsError, p.out.CostUSD = ev.Result, ev.IsError || ev.Subtype != "success", ev.Cost
		if p.out.FinalText == "" {
			p.out.FinalText = p.lastText
		}
		if p.out.IsError {
			p.out.ErrorText = ev.Result
			if p.out.ErrorText == "" {
				p.out.ErrorText = ev.Subtype
			}
		}
		payload := map[string]any{"text": clip(ev.Result), "is_error": p.out.IsError}
		if ev.Cost != nil {
			payload["cost_usd"] = *ev.Cost
		}
		return []FeedItem{{domain.RunEventResult, payload}}
	}
	return nil
}

func (p *claudeParser) Outcome() Outcome {
	if p.out.FinalText == "" {
		p.out.FinalText = p.lastText
	}
	return p.out
}

func filePath(input any) string {
	m, ok := input.(map[string]any)
	if !ok {
		return ""
	}
	for _, k := range []string{"file_path", "path", "notebook_path"} {
		if s, ok := m[k].(string); ok {
			return s
		}
	}
	return ""
}

func toolOutput(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		var b strings.Builder
		for _, p := range parts {
			b.WriteString(p.Text)
		}
		return b.String()
	}
	return string(raw)
}

// --- codex: exec --json ---

type codexParser struct {
	out      Outcome
	lastText string
}

func (p *codexParser) Feed(line []byte) []FeedItem {
	var ev struct {
		Type     string          `json:"type"`
		ThreadID string          `json:"thread_id"`
		Item     json.RawMessage `json:"item"`
		Message  string          `json:"message"`
		Error    *struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage map[string]any `json:"usage"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "thread.started":
		p.out.SessionID = ev.ThreadID
	case "item.started", "item.completed":
		var it struct {
			ID               string `json:"id"`
			Type             string `json:"type"`
			Text             string `json:"text"`
			Command          string `json:"command"`
			AggregatedOutput string `json:"aggregated_output"`
			ExitCode         *int   `json:"exit_code"`
			Status           string `json:"status"`
			Changes          []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
			Server string `json:"server"`
			Tool   string `json:"tool"`
		}
		if json.Unmarshal(ev.Item, &it) != nil {
			return nil
		}
		started := ev.Type == "item.started"
		switch it.Type {
		case "agent_message":
			if started || strings.TrimSpace(it.Text) == "" {
				return nil
			}
			p.lastText = it.Text
			return []FeedItem{{domain.RunEventAgentText, map[string]any{"text": clip(it.Text)}}}
		case "command_execution":
			if started {
				return []FeedItem{{domain.RunEventToolCall, map[string]any{"id": it.ID, "tool": "shell", "input": clip(it.Command)}}}
			}
			payload := map[string]any{"id": it.ID, "output": clip(it.AggregatedOutput), "is_error": it.Status == "failed"}
			if it.ExitCode != nil {
				payload["exit_code"] = *it.ExitCode
				payload["is_error"] = *it.ExitCode != 0
			}
			return []FeedItem{{domain.RunEventToolResult, payload}}
		case "file_change":
			if started {
				return nil
			}
			var items []FeedItem
			for _, c := range it.Changes {
				items = append(items, FeedItem{domain.RunEventFileChange, map[string]any{"path": c.Path, "change": c.Kind}})
			}
			return items
		case "mcp_tool_call":
			if started {
				return []FeedItem{{domain.RunEventToolCall, map[string]any{"id": it.ID, "tool": it.Server + "." + it.Tool}}}
			}
			return []FeedItem{{domain.RunEventToolResult, map[string]any{"id": it.ID, "is_error": it.Status == "failed"}}}
		case "error":
			if started {
				return nil
			}
			return []FeedItem{{domain.RunEventError, map[string]any{"message": clip(it.Text)}}}
		}
	case "turn.completed":
		if ev.Usage != nil {
			return []FeedItem{{domain.RunEventResult, map[string]any{"usage": ev.Usage}}}
		}
	case "turn.failed":
		p.out.IsError = true
		if ev.Error != nil {
			p.out.ErrorText = ev.Error.Message
		}
		return []FeedItem{{domain.RunEventError, map[string]any{"message": clip(p.out.ErrorText)}}}
	case "error":
		p.out.IsError = true
		if p.out.ErrorText == "" {
			p.out.ErrorText = ev.Message
		}
		return []FeedItem{{domain.RunEventError, map[string]any{"message": clip(ev.Message)}}}
	}
	return nil
}

func (p *codexParser) Outcome() Outcome {
	p.out.FinalText = p.lastText
	return p.out
}

// --- deepseek: dsh --profile headless --json ---
//
// Known events (dsh 0.2.2-rc.5): session {sessionId}, status {phase, turn,
// step, reason}, final {sessionId, reason}. Text and tool events are matched
// by common field names; anything unknown is kept as a log item.

type dshParser struct {
	out      Outcome
	lastText string
}

func (p *dshParser) Feed(line []byte) []FeedItem {
	var ev map[string]any
	if json.Unmarshal(line, &ev) != nil {
		return nil
	}
	typ, _ := ev["type"].(string)
	if id, ok := ev["sessionId"].(string); ok && id != "" {
		p.out.SessionID = id
	}
	switch typ {
	case "session":
		return nil
	case "status":
		if r, ok := ev["reason"].(map[string]any); ok && r["kind"] == "error" {
			return []FeedItem{{domain.RunEventError, map[string]any{"message": clip(errMessage(r))}}}
		}
		return nil
	case "final":
		if r, ok := ev["reason"].(map[string]any); ok && r["kind"] == "error" {
			p.out.IsError, p.out.ErrorText = true, errMessage(r)
		}
		if t := firstString(ev, "text", "output", "message", "answer", "result"); t != "" {
			p.lastText = t
		}
		return []FeedItem{{domain.RunEventResult, map[string]any{"text": clip(p.lastText), "is_error": p.out.IsError}}}
	}
	lt := strings.ToLower(typ)
	switch {
	case strings.Contains(lt, "tool") && (strings.Contains(lt, "result") || strings.Contains(lt, "end") || strings.Contains(lt, "output")):
		return []FeedItem{{domain.RunEventToolResult, map[string]any{"type": typ, "output": clip(firstString(ev, "output", "result", "content", "text"))}}}
	case strings.Contains(lt, "tool"):
		return []FeedItem{{domain.RunEventToolCall, map[string]any{"type": typ, "tool": firstString(ev, "name", "tool", "toolName"), "input": short(ev["input"])}}}
	case strings.Contains(lt, "error"):
		return []FeedItem{{domain.RunEventError, map[string]any{"message": clip(firstString(ev, "message", "error"))}}}
	}
	if t := firstString(ev, "text", "content", "message"); t != "" && !strings.Contains(lt, "delta") {
		p.lastText = t
		return []FeedItem{{domain.RunEventAgentText, map[string]any{"text": clip(t), "type": typ}}}
	}
	return []FeedItem{{"log", map[string]any{"type": typ, "raw": short(ev)}}}
}

func (p *dshParser) Outcome() Outcome {
	p.out.FinalText = p.lastText
	return p.out
}

func errMessage(reason map[string]any) string {
	if e, ok := reason["error"].(map[string]any); ok {
		if m, ok := e["message"].(string); ok {
			return m
		}
	}
	return short(reason)
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}
