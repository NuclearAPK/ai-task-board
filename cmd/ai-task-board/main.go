// Command ai-task-board runs a personal kanban board for AI coding sessions.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/NuclearAPK/ai-task-board/internal/api"
	"github.com/NuclearAPK/ai-task-board/internal/auth"
	"github.com/NuclearAPK/ai-task-board/internal/config"
	"github.com/NuclearAPK/ai-task-board/internal/jira"
	"github.com/NuclearAPK/ai-task-board/internal/mcpserver"
	"github.com/NuclearAPK/ai-task-board/internal/service"
	"github.com/NuclearAPK/ai-task-board/internal/store"
	"github.com/NuclearAPK/ai-task-board/internal/web"
)

// version is set at build time via -ldflags.
var version = "dev"

func main() {
	args := os.Args[1:]
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	ctx := context.Background()
	switch cmd {
	case "version", "--version":
		fmt.Println(version)
		return
	case "serve":
		err = run(args)
	case "passwd":
		err = runPasswd(ctx, args, os.Stdin, os.Stdout)
	case "token":
		err = runToken(ctx, args, os.Stdout)
	case "runner":
		err = runRunner(args)
	case "help":
		fmt.Print(usage)
		return
	default:
		err = fmt.Errorf("unknown command %q; run `ai-task-board help`", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ai-task-board:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	cfg, err := config.Load(args, config.OSGetenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = st.Close() }()

	authSvc := auth.New(st)
	loopback := config.CheckLoopback(cfg.Addr, false) == nil
	if !loopback {
		set, err := authSvc.PasswordSet(ctx)
		if err != nil {
			return err
		}
		if !set {
			return errors.New("a password is required to listen on a non-loopback address; run `ai-task-board passwd` first")
		}
	}

	var opts []service.Option
	if cfg.JiraEnabled() {
		opts = append(opts, service.WithJira(jira.New(cfg.JiraURL, cfg.JiraToken), jira.BuildComment))
	}
	svc := service.New(st, opts...)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":"ok","version":%q}`, version)
	})
	apiHandler := api.New(svc, logger, version)
	apiHandler.Register(mux)
	apiHandler.RegisterRunner(mux)
	apiHandler.RegisterRuns(mux)
	apiHandler.RegisterStream(mux)
	go reapLoop(ctx, svc, logger)
	mux.Handle("/mcp", mcpserver.Handler(mcpserver.New(svc, version)))
	web.Register(mux)
	guard := auth.NewGuard(authSvc, loopback, logger)
	guard.Handlers().Register(mux)

	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: guard.Middleware(mux), ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 1)
	go func() {
		logger.Info("listening", "url", "http://"+ln.Addr().String(), "db", cfg.DBPath, "jira", cfg.JiraEnabled(), "local_mode", loopback, "version", version)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errc <- err
		}
		close(errc)
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// reapLoop fails runs whose runner stopped sending heartbeats.
func reapLoop(ctx context.Context, svc *service.Service, log *slog.Logger) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := svc.ReapExpired(ctx); err != nil {
				log.Error("reap expired runs", "err", err)
			} else if n > 0 {
				log.Info("runs failed: runner lost", "count", n)
			}
		}
	}
}
