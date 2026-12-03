// Command fakeharness imitates `claude -p --output-format stream-json` for
// runner integration tests. The prompt (stdin) selects the behaviour:
// "MODE:sleep" sleeps for a minute, "MODE:question" ends with QUESTION:,
// anything else ends with DONE:. It also commits a file in the work dir.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func arg(name string) string {
	for i, a := range os.Args {
		if a == name && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
	}
	return ""
}

func text(sid, s string) {
	emit(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": s}}}})
}

func main() {
	in, _ := io.ReadAll(os.Stdin)
	prompt := string(in)
	sid := arg("--session-id")
	resumed := arg("--resume")
	if resumed != "" {
		sid = resumed
	}
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": sid})
	if resumed != "" {
		text(sid, "resumed:"+resumed)
	} else {
		text(sid, "started")
	}
	if strings.Contains(prompt, "MODE:sleep") {
		time.Sleep(60 * time.Second)
		return
	}
	// A tool call that leaks a token, to exercise redaction.
	emit(map[string]any{"type": "assistant", "session_id": sid, "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "echo"}}}}})
	emit(map[string]any{"type": "user", "session_id": sid, "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "token ghp_" + strings.Repeat("x", 36)}}}})

	_ = os.WriteFile("fake.txt", []byte(time.Now().String()), 0o644)
	_ = exec.Command("git", "add", "fake.txt").Run()
	c := exec.Command("git", "-c", "user.name=fake", "-c", "user.email=fake@example.com", "commit", "-qm", "fake work")
	_ = c.Run()

	final := "DONE: fake work"
	if strings.Contains(prompt, "MODE:question") {
		final = "QUESTION: which option?"
	}
	text(sid, final)
	emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": final, "session_id": sid, "total_cost_usd": 0.01})
}
