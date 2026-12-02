package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/domain"
)

// Timing knobs; tests shorten them.
var (
	heartbeatEvery = 20 * time.Second
	flushEvery     = 2 * time.Second
	cleanupEvery   = 10 * time.Minute
	claimWait      = 30 * time.Second
	retryDelay     = 5 * time.Second
	minuteUnit     = time.Minute // max_minutes are multiplied by this
)

// Runner claims tasks from the board and runs harnesses for them.
type Runner struct {
	cfg     *Config
	client  *Client
	git     Git
	redact  *Redactor
	log     *slog.Logger
	version string

	mu     sync.Mutex
	active map[string]bool // task keys running here
}

// New creates a runner.
func New(cfg *Config, version string, log *slog.Logger) *Runner {
	return &Runner{
		cfg:     cfg,
		client:  NewClient(cfg.BoardURL, cfg.Token()),
		redact:  NewRedactor(cfg.Token()),
		log:     log,
		version: version,
		active:  map[string]bool{},
	}
}

// Run serves until ctx is cancelled.
func (r *Runner) Run(ctx context.Context) error {
	info := domain.RunnerInfo{Name: r.cfg.Name, Version: r.version, OS: runtime.GOOS,
		Harnesses: r.cfg.EnabledHarnesses(), Repos: r.cfg.RepoPaths()}
	if err := r.client.Register(ctx, info); err != nil {
		return fmt.Errorf("register: %w", err)
	}
	r.log.Info("runner registered", "board", r.cfg.BoardURL, "name", r.cfg.Name, "harnesses", info.Harnesses)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.cleanupLoop(ctx) }()

	slots := make(chan struct{}, r.cfg.MaxParallel)
	for ctx.Err() == nil {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			continue
		}
		claim, err := r.client.Claim(ctx, r.cfg.EnabledHarnesses(), claimWait)
		if err != nil || claim == nil {
			<-slots
			if err != nil && ctx.Err() == nil {
				r.log.Warn("claim failed", "err", err)
				sleep(ctx, retryDelay)
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			r.execute(ctx, claim)
		}()
	}
	wg.Wait()
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (r *Runner) setActive(key string, on bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if on {
		r.active[key] = true
	} else {
		delete(r.active, key)
	}
}

func (r *Runner) activeSet() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]bool, len(r.active))
	for k := range r.active {
		out[k] = true
	}
	return out
}

// execute runs one claimed run end to end (spec §6.3).
func (r *Runner) execute(ctx context.Context, c *ClaimResult) {
	run, task := c.Run, c.Task
	log := r.log.With("task", task.Key, "run", run.ID, "harness", run.Harness)
	r.setActive(task.Key, true)
	defer r.setActive(task.Key, false)

	// Finishing must survive runner shutdown long enough to report.
	finish := func(in FinishInput) {
		fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		in.Summary = r.redact.String(in.Summary)
		if err := r.client.Finish(fctx, run.ID, in); err != nil {
			log.Error("finish failed", "err", err)
		}
	}

	if err := r.cfg.CheckTask(task, run.Harness); err != nil {
		log.Warn("policy rejected", "err", err)
		finish(FinishInput{State: domain.RunFailed, Reason: domain.ReasonPolicyRejected, Summary: err.Error()})
		return
	}
	repo := filepath.Clean(filepath.FromSlash(task.RepoPath))
	wt, err := r.git.EnsureWorktree(ctx, repo, task.Key, task.BaseBranch)
	if err != nil {
		finish(FinishInput{State: domain.RunFailed, Reason: domain.ReasonHarnessError, Summary: "worktree: " + err.Error()})
		return
	}
	_ = r.git.RecordBase(ctx, wt)
	common, _ := r.git.run(ctx, repo, "rev-parse", "--path-format=absolute", "--git-common-dir")

	prompt := run.Prompt
	if strings.Contains(prompt, domain.GitStateMarker) {
		prompt = strings.ReplaceAll(prompt, domain.GitStateMarker, strings.TrimSpace(r.git.GitState(ctx, wt)))
	}
	inv, err := BuildInvocation(r.cfg.Harness[string(run.Harness)], RunSpec{
		Harness: run.Harness, Prompt: prompt, ResumeSession: run.ResumeSession,
		Model: task.Model, MaxBudgetUSD: task.MaxBudgetUSD, Worktree: wt, GitCommonDir: common,
	})
	if err != nil {
		finish(FinishInput{State: domain.RunFailed, Reason: domain.ReasonHarnessError, Summary: err.Error()})
		return
	}
	log.Info("run started", "worktree", wt.Path)
	res := r.runHarness(ctx, run, task, inv, log)
	finish(res)
	log.Info("run finished", "state", res.State, "reason", res.Reason)
}

// runHarness starts the process, streams events, heartbeats and enforces limits.
func (r *Runner) runHarness(ctx context.Context, run domain.Run, task domain.Task, inv *Invocation, log *slog.Logger) FinishInput {
	parser, err := NewParser(run.Harness)
	if err != nil {
		return FinishInput{State: domain.RunFailed, Reason: domain.ReasonHarnessError, Summary: err.Error()}
	}
	limit := time.Duration(task.MaxMinutes) * minuteUnit
	if limit <= 0 {
		limit = 30 * minuteUnit
	}
	if run.Kind == domain.RunHandoffNote {
		limit = min(limit, domain.HandoffNoteMinutes*minuteUnit)
	}

	cmd := exec.Command(inv.Path, inv.Args...)
	cmd.Dir = inv.Dir
	cmd.Stdin = strings.NewReader(inv.Stdin)
	setProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return FinishInput{State: domain.RunFailed, Reason: domain.ReasonHarnessError, Summary: err.Error()}
	}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return FinishInput{State: domain.RunFailed, Reason: domain.ReasonHarnessError,
			Summary: fmt.Sprintf("cannot start %s: %v", inv.Path, err)}
	}

	feed := newFeed(r, run.ID, log)
	var (
		stopReason string // "", "stopped", "time_limit", "shutdown"
		stopMu     sync.Mutex
	)
	kill := func(reason string) {
		stopMu.Lock()
		defer stopMu.Unlock()
		if stopReason == "" {
			stopReason = reason
			killTree(cmd)
		}
	}

	done := make(chan struct{})
	var bg sync.WaitGroup
	bg.Add(1)
	go func() { // heartbeat, stop requests, time limit, shutdown
		defer bg.Done()
		hb := time.NewTicker(heartbeatEvery)
		defer hb.Stop()
		deadline := time.NewTimer(limit)
		defer deadline.Stop()
		beat := func() {
			stop, err := r.client.Heartbeat(ctx, run.ID)
			if err != nil {
				log.Warn("heartbeat failed", "err", err)
			} else if stop {
				kill("stopped")
			}
		}
		beat()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				kill("shutdown")
				return
			case <-deadline.C:
				kill(domain.ReasonTimeLimit)
			case <-hb.C:
				beat()
			}
		}
	}()
	bg.Add(1)
	go func() { defer bg.Done(); feed.loop(done) }()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		for _, it := range parser.Feed(sc.Bytes()) {
			feed.add(it.Kind, r.redact.Payload(it.Payload))
		}
	}
	waitErr := cmd.Wait()
	close(done)
	bg.Wait()
	feed.flush()

	out := parser.Outcome()
	if out.SessionID == "" {
		out.SessionID = inv.NewSessionID
	}
	if out.SessionID == "" {
		out.SessionID = run.ResumeSession
	}
	res := FinishInput{AgentSessionID: out.SessionID, CostUSD: out.CostUSD}
	switch stopReason {
	case "stopped":
		res.State, res.Reason, res.Summary = domain.RunStopped, "stopped by user", "Run stopped by the user."
		return res
	case domain.ReasonTimeLimit:
		res.State, res.Reason, res.Summary = domain.RunFailed, domain.ReasonTimeLimit, fmt.Sprintf("Run exceeded %d minutes and was stopped.", task.MaxMinutes)
		return res
	case "shutdown":
		res.State, res.Reason, res.Summary = domain.RunFailed, "runner_shutdown", "Runner was shut down during the run."
		return res
	}
	if waitErr != nil && out.FinalText == "" && !out.IsError {
		out.IsError = true
		out.ErrorText = strings.TrimSpace(fmt.Sprintf("%v\n%s", waitErr, stderr.String()))
	}
	if run.Kind == domain.RunHandoffNote {
		if out.IsError {
			res.State, res.Reason, res.Summary = domain.RunFailed, domain.ReasonHarnessError, truncate(out.ErrorText, 2000)
		} else {
			res.State, res.Summary = domain.RunDone, HandoffNote(out.FinalText)
		}
		return res
	}
	res.State, res.Reason, res.Summary = Verdict(out)
	return res
}

// HandoffNote extracts the note after HANDOFF:, or returns the whole text.
func HandoffNote(text string) string {
	if i := strings.LastIndex(text, "HANDOFF:"); i >= 0 {
		return strings.TrimSpace(text[i+len("HANDOFF:"):])
	}
	return strings.TrimSpace(text)
}

// feed numbers, batches and uploads events.
type feed struct {
	r     *Runner
	runID int64
	log   *slog.Logger

	mu      sync.Mutex
	seq     int64
	pending []domain.RunEvent
}

func newFeed(r *Runner, runID int64, log *slog.Logger) *feed {
	return &feed{r: r, runID: runID, log: log}
}

func (f *feed) add(kind string, payload map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.pending = append(f.pending, domain.RunEvent{RunID: f.runID, Seq: f.seq, Kind: kind, Payload: payload, CreatedAt: time.Now().UTC()})
}

func (f *feed) loop(done <-chan struct{}) {
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			f.flush()
		}
	}
}

// flush sends pending events; on failure they stay queued (the board ignores duplicates).
func (f *feed) flush() {
	f.mu.Lock()
	batch := append([]domain.RunEvent(nil), f.pending...)
	f.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := f.r.client.Events(ctx, f.runID, batch); err != nil {
		f.log.Warn("send events failed", "err", err, "count", len(batch))
		return
	}
	f.mu.Lock()
	f.pending = f.pending[len(batch):]
	f.mu.Unlock()
}

// tailBuffer keeps the last 8 KB of a stream.
type tailBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf.Write(p)
	if t.buf.Len() > 8192 {
		b := t.buf.Bytes()
		keep := append([]byte(nil), b[len(b)-8192:]...)
		t.buf.Reset()
		t.buf.Write(keep)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

var _ io.Writer = (*tailBuffer)(nil)

// cleanupLoop removes merged worktrees in allowlisted repositories.
func (r *Runner) cleanupLoop(ctx context.Context) {
	r.cleanupOnce(ctx)
	t := time.NewTicker(cleanupEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.cleanupOnce(ctx)
		}
	}
}

func (r *Runner) cleanupOnce(ctx context.Context) {
	for _, repo := range r.cfg.Repo {
		results, err := r.git.Cleanup(ctx, repo.Path, r.activeSet(), time.Now())
		if err != nil {
			r.log.Warn("cleanup failed", "repo", repo.Path, "err", err)
			continue
		}
		for _, res := range results {
			var kind string
			switch res.Action {
			case "removed":
				kind = "worktree_removed"
			case "stale":
				kind = "worktree_stale"
			default:
				continue
			}
			r.log.Info("worktree "+res.Action, "task", res.TaskKey, "reason", res.Reason)
			err := r.client.TaskEvent(ctx, res.TaskKey, kind, map[string]any{"repo": filepath.ToSlash(repo.Path), "reason": res.Reason})
			var apiErr *APIError
			if err != nil && (!errors.As(err, &apiErr) || apiErr.Status != 403) {
				r.log.Warn("report cleanup failed", "task", res.TaskKey, "err", err)
			}
		}
	}
}
