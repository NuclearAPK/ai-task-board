package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// WorktreeDir is where task worktrees live inside a repository.
const WorktreeDir = ".ai-task-board/worktrees"

// StaleAfter is how long an unmerged worktree may sit before it is reported.
const StaleAfter = 14 * 24 * time.Hour

// Git runs git commands. Tests use the real git binary on temp repositories.
type Git struct {
	Bin string // "git" by default
}

func (g Git) run(ctx context.Context, dir string, args ...string) (string, error) {
	bin := g.Bin
	if bin == "" {
		bin = "git"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (g Git) ok(ctx context.Context, dir string, args ...string) bool {
	_, err := g.run(ctx, dir, args...)
	return err == nil
}

// TaskBranch is the branch a task works on.
func TaskBranch(taskKey string) string { return "tb/" + taskKey }

// WorktreePath is the worktree directory of a task.
func WorktreePath(repo, taskKey string) string {
	return filepath.Join(repo, filepath.FromSlash(WorktreeDir), taskKey)
}

// Worktree is a prepared task worktree.
type Worktree struct {
	Repo, Path, Branch, Base string
}

// EnsureWorktree creates or reuses the task worktree on branch tb/<key>,
// starting from base (or the repository default branch when base is empty).
func (g Git) EnsureWorktree(ctx context.Context, repo, taskKey, base string) (*Worktree, error) {
	if !g.ok(ctx, repo, "rev-parse", "--git-dir") {
		return nil, fmt.Errorf("%s is not a git repository", repo)
	}
	if err := g.excludeWorktreeDir(ctx, repo); err != nil {
		return nil, err
	}
	hasRemote := g.ok(ctx, repo, "remote", "get-url", "origin")
	if hasRemote {
		// Best effort: an offline runner can still work from local refs.
		_, _ = g.run(ctx, repo, "fetch", "--quiet", "--prune", "origin")
	}
	if base == "" {
		base = g.defaultBranch(ctx, repo)
	}
	wt := &Worktree{Repo: repo, Path: WorktreePath(repo, taskKey), Branch: TaskBranch(taskKey), Base: base}

	if _, err := os.Stat(filepath.Join(wt.Path, ".git")); err == nil {
		return wt, nil // reuse
	}
	_, _ = g.run(ctx, repo, "worktree", "prune")
	if g.ok(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+wt.Branch) {
		if _, err := g.run(ctx, repo, "worktree", "add", wt.Path, wt.Branch); err != nil {
			return nil, err
		}
		return wt, nil
	}
	start := base
	if hasRemote && g.ok(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base) {
		start = "origin/" + base
	}
	if !g.ok(ctx, repo, "rev-parse", "--verify", "--quiet", start+"^{commit}") {
		return nil, fmt.Errorf("base branch %q not found in %s", base, repo)
	}
	if _, err := g.run(ctx, repo, "worktree", "add", "--no-track", "-b", wt.Branch, wt.Path, start); err != nil {
		return nil, err
	}
	return wt, nil
}

// defaultBranch returns origin's HEAD branch, else the current branch, else "main".
func (g Git) defaultBranch(ctx context.Context, repo string) string {
	if ref, err := g.run(ctx, repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil && ref != "" {
		return strings.TrimPrefix(ref, "origin/")
	}
	if b, err := g.run(ctx, repo, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil && b != "" {
		return b
	}
	return "main"
}

// excludeWorktreeDir keeps .ai-task-board/ out of git status without touching tracked files.
func (g Git) excludeWorktreeDir(ctx context.Context, repo string) error {
	common, err := g.run(ctx, repo, "rev-parse", "--git-common-dir")
	if err != nil {
		return err
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(repo, common)
	}
	p := filepath.Join(common, "info", "exclude")
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "/.ai-task-board/") {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	prefix := ""
	if len(b) > 0 && !bytes.HasSuffix(b, []byte("\n")) {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + "# ai-task-board worktrees\n/.ai-task-board/\n")
	return err
}

// GitState summarizes a worktree for a handoff (spec §6.7).
func (g Git) GitState(ctx context.Context, wt *Worktree) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Branch: %s (from %s)\n", wt.Branch, wt.Base)
	baseRef := wt.Base
	if g.ok(ctx, wt.Path, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+wt.Base) {
		baseRef = "origin/" + wt.Base
	}
	if log, err := g.run(ctx, wt.Path, "log", "--oneline", "--no-decorate", "-n", "50", baseRef+"..HEAD"); err == nil {
		if log == "" {
			log = "(no commits yet)"
		}
		b.WriteString("\nCommits since base:\n" + log + "\n")
	}
	if st, err := g.run(ctx, wt.Path, "status", "--short"); err == nil {
		if st == "" {
			st = "(clean)"
		}
		b.WriteString("\nWorking tree:\n" + st + "\n")
	}
	if stat, err := g.run(ctx, wt.Path, "diff", "--stat", baseRef); err == nil && stat != "" {
		b.WriteString("\nChanges against base:\n" + stat + "\n")
	}
	return b.String()
}

// CleanupResult reports what happened to one worktree.
type CleanupResult struct {
	TaskKey string
	Action  string // "removed", "stale", "kept"
	Reason  string
}

// Cleanup removes worktrees of merged task branches in repo (spec §6.3.1).
// active lists task keys currently running on this runner; they are skipped.
func (g Git) Cleanup(ctx context.Context, repo string, active map[string]bool, now time.Time) ([]CleanupResult, error) {
	dir := filepath.Join(repo, filepath.FromSlash(WorktreeDir))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hasRemote := g.ok(ctx, repo, "remote", "get-url", "origin")
	if hasRemote {
		_, _ = g.run(ctx, repo, "fetch", "--quiet", "--prune", "origin")
	}
	var out []CleanupResult
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "TB-") {
			continue
		}
		key := e.Name()
		if active[key] {
			continue
		}
		res := g.cleanupOne(ctx, repo, key, hasRemote, now)
		out = append(out, res)
	}
	return out, nil
}

// HarnessNoise lists untracked files that harnesses or their MCP servers
// leave in the working directory. They do not count as uncommitted work.
var HarnessNoise = []string{"mcp-server.log"}

// splitHarnessNoise parses `git status --porcelain` output and returns the
// untracked noise files, and whether anything else is uncommitted.
func splitHarnessNoise(status string) (noise []string, dirty bool) {
	for _, line := range strings.Split(status, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if f, ok := strings.CutPrefix(line, "?? "); ok && slices.Contains(HarnessNoise, strings.Trim(f, `"`)) {
			noise = append(noise, strings.Trim(f, `"`))
			continue
		}
		dirty = true
	}
	return noise, dirty
}

func (g Git) cleanupOne(ctx context.Context, repo, key string, hasRemote bool, now time.Time) CleanupResult {
	path := WorktreePath(repo, key)
	branch := TaskBranch(key)
	if st, err := g.run(ctx, path, "status", "--porcelain"); err != nil {
		return CleanupResult{TaskKey: key, Action: "kept", Reason: "cannot read worktree status"}
	} else if noise, dirty := splitHarnessNoise(st); dirty {
		return g.maybeStale(ctx, path, key, now, "uncommitted changes")
	} else {
		// Harness noise is not work; git worktree remove refuses while
		// untracked files exist, so drop it first.
		for _, f := range noise {
			_ = os.Remove(filepath.Join(path, filepath.FromSlash(f)))
		}
	}
	base := g.branchBase(ctx, repo, branch)
	baseRef := base
	if hasRemote && g.ok(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+base) {
		baseRef = "origin/" + base
	}
	if !g.merged(ctx, repo, branch, baseRef, hasRemote) {
		return g.maybeStale(ctx, path, key, now, "branch not merged into "+baseRef)
	}
	if _, err := g.run(ctx, repo, "worktree", "remove", path); err != nil {
		return CleanupResult{TaskKey: key, Action: "kept", Reason: err.Error()}
	}
	// -D is safe here: merged() verified that base already contains the work.
	if _, err := g.run(ctx, repo, "branch", "-D", branch); err != nil {
		return CleanupResult{TaskKey: key, Action: "removed", Reason: "worktree removed; branch delete failed: " + err.Error()}
	}
	_ = os.Remove(path + ".stale-reported")
	return CleanupResult{TaskKey: key, Action: "removed", Reason: "merged into " + baseRef}
}

// merged reports whether base already contains all work of branch:
// fast-forward/merge (branch is an ancestor), or squash/rebase where the
// branch was pushed, its remote branch is gone, and merging it into base
// would not change base's tree.
func (g Git) merged(ctx context.Context, repo, branch, baseRef string, hasRemote bool) bool {
	if g.ok(ctx, repo, "merge-base", "--is-ancestor", branch, baseRef) {
		return true
	}
	if !hasRemote {
		return false
	}
	pushed, _ := g.run(ctx, repo, "config", "--get", "branch."+branch+".pushed")
	upstream, _ := g.run(ctx, repo, "config", "--get", "branch."+branch+".remote")
	if pushed == "" && upstream == "" {
		return false
	}
	if g.ok(ctx, repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+branch) {
		return false // still open on the remote
	}
	tree, err := g.run(ctx, repo, "merge-tree", "--write-tree", baseRef, branch)
	if err != nil {
		return false // conflicts or old git: keep
	}
	baseTree, err := g.run(ctx, repo, "rev-parse", baseRef+"^{tree}")
	if err != nil {
		return false
	}
	return strings.SplitN(tree, "\n", 2)[0] == baseTree
}

// branchBase reads the base recorded for a task branch, defaulting to the repo default.
func (g Git) branchBase(ctx context.Context, repo, branch string) string {
	if b, err := g.run(ctx, repo, "config", "--get", "branch."+branch+".tbBase"); err == nil && b != "" {
		return b
	}
	return g.defaultBranch(ctx, repo)
}

// RecordBase remembers the base branch of a task branch for cleanup.
func (g Git) RecordBase(ctx context.Context, wt *Worktree) error {
	_, err := g.run(ctx, wt.Repo, "config", "branch."+wt.Branch+".tbBase", wt.Base)
	return err
}

// MarkPushed records that the task branch was pushed (squash detection).
func (g Git) MarkPushed(ctx context.Context, wt *Worktree) error {
	_, err := g.run(ctx, wt.Repo, "config", "branch."+wt.Branch+".pushed", "true")
	return err
}

func (g Git) maybeStale(ctx context.Context, path, key string, now time.Time, reason string) CleanupResult {
	marker := path + ".stale-reported"
	if _, err := os.Stat(marker); err == nil {
		return CleanupResult{TaskKey: key, Action: "kept", Reason: reason}
	}
	last := lastActivity(ctx, g, path)
	if now.Sub(last) < StaleAfter {
		return CleanupResult{TaskKey: key, Action: "kept", Reason: reason}
	}
	_ = os.WriteFile(marker, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o644)
	return CleanupResult{TaskKey: key, Action: "stale", Reason: reason}
}

func lastActivity(ctx context.Context, g Git, path string) time.Time {
	var last time.Time
	if s, err := g.run(ctx, path, "log", "-1", "--format=%cI"); err == nil {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			last = t
		}
	}
	if fi, err := os.Stat(path); err == nil && fi.ModTime().After(last) {
		last = fi.ModTime()
	}
	return last
}
