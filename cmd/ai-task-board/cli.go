package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/config"
	"github.com/NuclearAPK/ai-task-board/internal/domain"
	"github.com/NuclearAPK/ai-task-board/internal/runner"
	"github.com/NuclearAPK/ai-task-board/internal/store"
)

const usage = `Usage:
  ai-task-board [serve] [--addr ADDR] [--db PATH] [--allow-remote]
  ai-task-board passwd [--db PATH]
  ai-task-board token create --name NAME [--scope read|write] [--runner NAME] [--db PATH]
  ai-task-board token list [--db PATH]
  ai-task-board token revoke ID [--db PATH]
  ai-task-board runner --config PATH
  ai-task-board version
`

// dbFlag adds --db to fs and returns a resolver for the effective path.
func dbFlag(fs *flag.FlagSet) func() (string, error) {
	db := fs.String("db", os.Getenv("TASKBOARD_DB"), "SQLite database path (env TASKBOARD_DB)")
	return func() (string, error) {
		if *db != "" {
			return *db, nil
		}
		dir, err := config.DataDir(runtime.GOOS, os.Getenv)
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, config.AppName+".db"), nil
	}
}

func openAuth(ctx context.Context, resolve func() (string, error)) (*auth.Service, func(), error) {
	path, err := resolve()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(ctx, path)
	if err != nil {
		return nil, nil, fmt.Errorf("open database: %w", err)
	}
	return auth.New(st), func() { _ = st.Close() }, nil
}

func runPasswd(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("passwd", flag.ContinueOnError)
	resolve := dbFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	svc, closeFn, err := openAuth(ctx, resolve)
	if err != nil {
		return err
	}
	defer closeFn()

	pw, err := readSecret(stdin, stdout, "New password: ")
	if err != nil {
		return err
	}
	if isTerminal(stdin) {
		again, err := readSecret(stdin, stdout, "Repeat password: ")
		if err != nil {
			return err
		}
		if again != pw {
			return errors.New("passwords do not match")
		}
	}
	if err := svc.SetPassword(ctx, pw); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "Password set. All web sessions were signed out.")
	return nil
}

func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) //nolint:gosec // fd fits in int
}

// readSecret reads without echo from a terminal, or one line from a pipe.
func readSecret(r io.Reader, w io.Writer, prompt string) (string, error) {
	if f, ok := r.(*os.File); ok && term.IsTerminal(int(f.Fd())) { //nolint:gosec // fd fits in int
		_, _ = fmt.Fprint(w, prompt)
		b, err := term.ReadPassword(int(f.Fd())) //nolint:gosec // fd fits in int
		_, _ = fmt.Fprintln(w)
		return string(b), err
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func runToken(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("token: expected create, list or revoke; run `ai-task-board help`")
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("token "+sub, flag.ContinueOnError)
	resolve := dbFlag(fs)
	name := fs.String("name", "", "token name")
	scope := fs.String("scope", "write", "read or write (personal tokens)")
	runner := fs.String("runner", "", "create a runner token for this runner name")
	// Allow positional arguments before flags: `token revoke 3 --db x.db`.
	var positional []string
	for len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		positional, rest = append(positional, rest[0]), rest[1:]
	}
	if err := fs.Parse(rest); err != nil {
		return err
	}
	positional = append(positional, fs.Args()...)
	svc, closeFn, err := openAuth(ctx, resolve)
	if err != nil {
		return err
	}
	defer closeFn()

	switch sub {
	case "create":
		kind, sc := domain.TokenPersonal, domain.Scope(*scope)
		if *runner != "" {
			kind, sc = domain.TokenRunner, domain.ScopeRunner
			if *name == "" {
				*name = *runner
			}
		}
		plain, t, err := svc.CreateToken(ctx, *name, kind, sc, *runner)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Token %d (%s, %s). Copy it now, it is not shown again:\n%s\n", t.ID, t.Name, t.Scope, plain)
		return nil
	case "list":
		list, err := svc.ListTokens(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "ID\tNAME\tKIND\tSCOPE\tRUNNER\tCREATED\tLAST USED\tREVOKED")
		for _, t := range list {
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, t.Kind, t.Scope, t.RunnerName,
				t.CreatedAt.Format("2006-01-02 15:04"), fmtOpt(t.LastUsedAt), fmtOpt(t.RevokedAt))
		}
		return tw.Flush()
	case "revoke":
		if len(positional) != 1 {
			return errors.New("token revoke: expected token ID")
		}
		id, err := strconv.ParseInt(positional[0], 10, 64)
		if err != nil {
			return fmt.Errorf("invalid token ID %q", positional[0])
		}
		if err := svc.RevokeToken(ctx, id); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "Token %d revoked.\n", id)
		return nil
	default:
		return fmt.Errorf("token: unknown command %q\n%s", sub, usage)
	}
}

func fmtOpt(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.Format("2006-01-02 15:04")
}

func runRunner(args []string) error {
	fs := flag.NewFlagSet("runner", flag.ContinueOnError)
	cfgPath := fs.String("config", os.Getenv("AI_TASK_BOARD_RUNNER_CONFIG"), "runner config file (env AI_TASK_BOARD_RUNNER_CONFIG)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *cfgPath == "" {
		return errors.New("runner: --config is required")
	}
	cfg, err := runner.LoadConfig(*cfgPath, os.Getenv)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runner.New(cfg, version, logger).Run(ctx)
}
