package runner

import (
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// Invocation is a prepared harness command. The prompt goes to stdin so that
// long handoffs do not hit command-line length limits (Windows: 32 KB).
type Invocation struct {
	Path  string
	Args  []string
	Dir   string
	Stdin string
	// NewSessionID is set when the runner chose the session id up front (claude-code).
	NewSessionID string
}

// RunSpec is what the runner knows about a run when building the command.
type RunSpec struct {
	Harness       domain.Harness
	Prompt        string
	ResumeSession string
	Model         string
	MaxBudgetUSD  *float64
	Worktree      *Worktree
	GitCommonDir  string // the main repository's .git, writable for commits
}

// BuildInvocation builds the harness command for a run (spec §6.3 step 4).
func BuildInvocation(cfg HarnessConfig, spec RunSpec) (*Invocation, error) {
	inv := &Invocation{Path: cfg.Command, Dir: spec.Worktree.Path, Stdin: spec.Prompt}
	switch spec.Harness {
	case domain.HarnessClaude:
		inv.Args = []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", cfg.PermissionMode}
		if spec.ResumeSession != "" {
			inv.Args = append(inv.Args, "--resume", spec.ResumeSession)
		} else {
			id, err := newUUID()
			if err != nil {
				return nil, err
			}
			inv.NewSessionID = id
			inv.Args = append(inv.Args, "--session-id", id)
		}
		if len(cfg.AllowedTools) > 0 {
			// One comma-joined value: the flag is variadic and would swallow later args.
			inv.Args = append(inv.Args, "--allowedTools", strings.Join(cfg.AllowedTools, ","))
		}
		if spec.MaxBudgetUSD != nil {
			inv.Args = append(inv.Args, "--max-budget-usd", strconv.FormatFloat(*spec.MaxBudgetUSD, 'f', -1, 64))
		}
		if spec.Model != "" {
			inv.Args = append(inv.Args, "--model", spec.Model)
		}
	case domain.HarnessCodex:
		if spec.ResumeSession != "" {
			inv.Args = []string{"exec", "resume", spec.ResumeSession, "--json"}
		} else {
			inv.Args = []string{"exec", "--json", "-C", spec.Worktree.Path, "--sandbox", cfg.Sandbox}
			if spec.GitCommonDir != "" {
				inv.Args = append(inv.Args, "--add-dir", spec.GitCommonDir)
			}
		}
		if spec.Model != "" {
			inv.Args = append(inv.Args, "-m", spec.Model)
		}
		inv.Args = append(inv.Args, "-")
	case domain.HarnessDeepSeek:
		inv.Args = []string{"--profile", "headless", "--json", "--permission-mode", cfg.PermissionMode, "--approval-policy", "never"}
		if spec.GitCommonDir != "" {
			inv.Args = append(inv.Args, "--add-dir", filepath.Clean(spec.GitCommonDir))
		}
		if spec.ResumeSession != "" {
			inv.Args = append(inv.Args, "--session-id", spec.ResumeSession)
		}
		inv.Args = append(inv.Args, "-")
	default:
		return nil, fmt.Errorf("unsupported harness %q", spec.Harness)
	}
	return inv, nil
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// Outcome is the parsed end of a run.
type Outcome struct {
	SessionID string
	FinalText string
	CostUSD   *float64
	IsError   bool
	ErrorText string
}

// Verdict maps an outcome to the run state and summary (spec §6.5).
func Verdict(o Outcome) (state domain.RunState, reason, summary string) {
	if marker, text, ok := findMarker(o.FinalText); ok {
		if marker == "DONE:" {
			return domain.RunDone, "", text
		}
		return domain.RunWaiting, "", text
	}
	if o.IsError {
		msg := o.ErrorText
		if msg == "" {
			msg = strings.TrimSpace(o.FinalText)
		}
		return domain.RunFailed, domain.ReasonHarnessError, truncate(msg, 2000)
	}
	return domain.RunWaiting, domain.ReasonNoMarker, "Agent ended without a result marker"
}

// findMarker returns the last DONE:/QUESTION: marker at a line start and the text after it.
func findMarker(s string) (marker, text string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(strings.TrimLeft(lines[i], "*_# "))
		for _, m := range []string{"DONE:", "QUESTION:"} {
			if strings.HasPrefix(l, m) {
				rest := strings.TrimSpace(strings.Trim(strings.TrimPrefix(l, m), "*_ "))
				tail := strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
				if tail != "" {
					rest = strings.TrimSpace(rest + "\n" + tail)
				}
				return m, rest, true
			}
		}
	}
	return "", "", false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
