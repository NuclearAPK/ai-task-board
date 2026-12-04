package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes origin (bare) and a clone with one commit on main.
func newRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	repo := filepath.Join(root, "repo")
	git(t, root, "init", "--bare", "-b", "main", origin)
	git(t, root, "clone", "-q", origin, repo)
	git(t, repo, "config", "user.name", "t")
	git(t, repo, "config", "user.email", "t@example.com")
	writeFile(t, filepath.Join(repo, "README.md"), "hello\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-qm", "init")
	git(t, repo, "push", "-q", "origin", "main")
	git(t, repo, "remote", "set-head", "origin", "main")
	return repo
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitIn(t *testing.T, dir, file, content, msg string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, file), content)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", msg)
}

func TestEnsureWorktree(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	g := Git{}
	wt, err := g.EnsureWorktree(ctx, repo, "TB-7", "")
	if err != nil {
		t.Fatal(err)
	}
	if wt.Branch != "tb/TB-7" || wt.Base != "main" {
		t.Fatalf("%+v", wt)
	}
	if b := git(t, wt.Path, "rev-parse", "--abbrev-ref", "HEAD"); b != "tb/TB-7" {
		t.Fatal("worktree branch", b)
	}
	if st := git(t, repo, "status", "--porcelain"); st != "" {
		t.Fatalf(".ai-task-board must be excluded from status, got %q", st)
	}
	again, err := g.EnsureWorktree(ctx, repo, "TB-7", "")
	if err != nil || again.Path != wt.Path {
		t.Fatal("reuse", again, err)
	}
	if _, err := g.EnsureWorktree(ctx, repo, "TB-8", "nope"); err == nil {
		t.Fatal("unknown base must fail")
	}
	commitIn(t, wt.Path, "a.txt", "a\n", "work")
	state := g.GitState(ctx, wt)
	if !strings.Contains(state, "work") || !strings.Contains(state, "tb/TB-7") || !strings.Contains(state, "a.txt") {
		t.Fatal(state)
	}
}

// AC-B13: merge / fast-forward.
func TestCleanupAfterMerge(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	g := Git{}
	wt, _ := g.EnsureWorktree(ctx, repo, "TB-1", "")
	_ = g.RecordBase(ctx, wt)
	commitIn(t, wt.Path, "f.txt", "f\n", "feature")
	git(t, repo, "merge", "-q", "--ff-only", "tb/TB-1")
	git(t, repo, "push", "-q", "origin", "main")

	res, err := g.Cleanup(ctx, repo, nil, time.Now())
	if err != nil || len(res) != 1 || res[0].Action != "removed" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatal("worktree dir must be gone")
	}
	if out := git(t, repo, "branch", "--list", "tb/TB-1"); out != "" {
		t.Fatal("branch must be deleted", out)
	}
}

// Harness noise (mcp-server.log) does not block cleanup; other untracked
// files still do.
func TestCleanupIgnoresHarnessNoise(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	g := Git{}
	wt, _ := g.EnsureWorktree(ctx, repo, "TB-6", "")
	_ = g.RecordBase(ctx, wt)
	commitIn(t, wt.Path, "n.txt", "n\n", "feature")
	writeFile(t, filepath.Join(wt.Path, "mcp-server.log"), "log\n")
	git(t, repo, "merge", "-q", "--ff-only", "tb/TB-6")
	git(t, repo, "push", "-q", "origin", "main")

	res, err := g.Cleanup(ctx, repo, nil, time.Now())
	if err != nil || len(res) != 1 || res[0].Action != "removed" {
		t.Fatalf("%+v %v", res, err)
	}

	if _, dirty := splitHarnessNoise("?? mcp-server.log\n?? notes.txt\n"); !dirty {
		t.Fatal("other untracked files must count as work")
	}
}

// AC-B13: squash merge with the remote branch deleted.
func TestCleanupAfterSquash(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	g := Git{}
	wt, _ := g.EnsureWorktree(ctx, repo, "TB-2", "")
	_ = g.RecordBase(ctx, wt)
	commitIn(t, wt.Path, "s1.txt", "1\n", "step 1")
	commitIn(t, wt.Path, "s2.txt", "2\n", "step 2")
	git(t, wt.Path, "push", "-q", "origin", "tb/TB-2")
	_ = g.MarkPushed(ctx, wt)

	// Squash-merge on the remote side, then delete the remote branch.
	git(t, repo, "merge", "-q", "--squash", "tb/TB-2")
	git(t, repo, "commit", "-qm", "squash TB-2")
	git(t, repo, "push", "-q", "origin", "main")
	git(t, repo, "push", "-q", "origin", "--delete", "tb/TB-2")

	res, _ := g.Cleanup(ctx, repo, nil, time.Now())
	if len(res) != 1 || res[0].Action != "removed" {
		t.Fatalf("squash-merged branch must be removed: %+v", res)
	}
}

// AC-B14: unmerged and dirty worktrees are kept; stale reported once.
func TestCleanupKeepsWork(t *testing.T) {
	ctx := context.Background()
	repo := newRepo(t)
	g := Git{}
	unmerged, _ := g.EnsureWorktree(ctx, repo, "TB-3", "")
	commitIn(t, unmerged.Path, "u.txt", "u\n", "unmerged work")
	dirty, _ := g.EnsureWorktree(ctx, repo, "TB-4", "")
	writeFile(t, filepath.Join(dirty.Path, "wip.txt"), "wip\n")
	running, _ := g.EnsureWorktree(ctx, repo, "TB-5", "")
	_ = running

	res, _ := g.Cleanup(ctx, repo, map[string]bool{"TB-5": true}, time.Now())
	if len(res) != 2 {
		t.Fatalf("active TB-5 must be skipped: %+v", res)
	}
	for _, r := range res {
		if r.Action != "kept" {
			t.Fatalf("%+v", r)
		}
	}

	later := time.Now().Add(StaleAfter + time.Hour)
	res, _ = g.Cleanup(ctx, repo, map[string]bool{"TB-5": true}, later)
	stale := 0
	for _, r := range res {
		if r.Action == "stale" {
			stale++
		}
	}
	if stale != 2 {
		t.Fatalf("both must be reported stale: %+v", res)
	}
	res, _ = g.Cleanup(ctx, repo, map[string]bool{"TB-5": true}, later)
	for _, r := range res {
		if r.Action == "stale" {
			t.Fatal("stale must be reported only once")
		}
	}
	for _, p := range []string{unmerged.Path, dirty.Path} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("work must not be deleted", p)
		}
	}
}
