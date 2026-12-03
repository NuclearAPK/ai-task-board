package domain

import "time"

// Harness is an agent host the runner can drive.
type Harness string

// Supported harnesses (spec 0002).
const (
	HarnessClaude   Harness = "claude-code"
	HarnessCodex    Harness = "codex"
	HarnessDeepSeek Harness = "deepseek"
)

// Harnesses lists supported harnesses.
var Harnesses = []Harness{HarnessClaude, HarnessCodex, HarnessDeepSeek}

// Valid reports whether h is supported.
func (h Harness) Valid() bool {
	for _, v := range Harnesses {
		if h == v {
			return true
		}
	}
	return false
}

// RunKind tells why a run was started.
type RunKind string

// Run kinds.
const (
	RunStart       RunKind = "start"        // first run of an agent session
	RunResume      RunKind = "resume"       // continue the same agent session
	RunSwitch      RunKind = "switch"       // new session in another harness with a handoff
	RunHandoffNote RunKind = "handoff_note" // graceful switch: ask the old session for a note
)

// GitStateMarker in a run prompt is replaced by the runner with the
// worktree's git state (branch, commits, status, diff stat).
const GitStateMarker = "<<GIT_STATE>>"

// HandoffNoteMinutes caps a graceful-switch note run.
const HandoffNoteMinutes = 5

// RunState is the lifecycle state of a run.
type RunState string

// Run states.
const (
	RunQueued  RunState = "queued"
	RunClaimed RunState = "claimed"
	RunRunning RunState = "running"
	RunDone    RunState = "done"
	RunWaiting RunState = "waiting"
	RunFailed  RunState = "failed"
	RunStopped RunState = "stopped"
)

// Active reports whether the run still occupies its task.
func (s RunState) Active() bool {
	return s == RunQueued || s == RunClaimed || s == RunRunning
}

// Terminal reports whether the run is finished.
func (s RunState) Terminal() bool {
	return s == RunDone || s == RunWaiting || s == RunFailed || s == RunStopped
}

// Run failure reasons.
const (
	ReasonRunnerLost     = "runner_lost"
	ReasonPolicyRejected = "policy_rejected"
	ReasonTimeLimit      = "time_limit"
	ReasonNoMarker       = "no_result_marker"
	ReasonHarnessError   = "harness_error"
)

// Run is one headless harness invocation.
type Run struct {
	ID             int64      `json:"id"`
	TaskID         int64      `json:"task_id"`
	Kind           RunKind    `json:"kind"`
	Harness        Harness    `json:"harness"`
	State          RunState   `json:"state"`
	Reason         string     `json:"reason,omitempty"`
	Message        string     `json:"message,omitempty"`        // the user's message for this run
	Prompt         string     `json:"prompt,omitempty"`         // full prompt sent to the harness (set by the board)
	ResumeSession  string     `json:"resume_session,omitempty"` // agent session to resume, if any
	RunnerName     string     `json:"runner_name,omitempty"`
	AgentSessionID string     `json:"agent_session_id,omitempty"`
	Summary        string     `json:"summary,omitempty"`
	CostUSD        *float64   `json:"cost_usd,omitempty"`
	LeaseUntil     *time.Time `json:"lease_until,omitempty"`
	StopRequested  bool       `json:"stop_requested"`
	CreatedAt      time.Time  `json:"created_at"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`

	// Graceful switch: set on a handoff_note run.
	SwitchTo      Harness `json:"switch_to,omitempty"`
	SwitchMessage string  `json:"switch_message,omitempty"`
}

// Run event kinds (spec §6.6).
const (
	RunEventAgentText  = "agent_text"
	RunEventToolCall   = "tool_call"
	RunEventToolResult = "tool_result"
	RunEventFileChange = "file_change"
	RunEventError      = "error"
	RunEventResult     = "result"
)

// RunEvent is one item of a run feed.
type RunEvent struct {
	RunID     int64          `json:"run_id"`
	Seq       int64          `json:"seq"`
	Kind      string         `json:"kind"`
	Payload   map[string]any `json:"payload,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
}

// RunnerInfo is what a runner reports at registration (informational).
type RunnerInfo struct {
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	OS        string    `json:"os"`
	Harnesses []Harness `json:"harnesses"`
	Repos     []string  `json:"repos"`
	LastSeen  time.Time `json:"last_seen"`
}

// AgentSession is a harness conversation used for a task.
type AgentSession struct {
	TaskID     int64     `json:"task_id"`
	Harness    Harness   `json:"harness"`
	SessionID  string    `json:"session_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
}
