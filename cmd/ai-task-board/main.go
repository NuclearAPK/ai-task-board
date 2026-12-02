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
	if len(os.Args) > 1 && (os.Args[1] == "version" || os.Args[1] == "--version") {
		fmt.Println(version)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ai-task-board:", err)
		os.Exit(1)
	}
}

func run() error {
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	cfg, err := config.Load(os.Args[1:], config.OSGetenv)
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
	api.New(svc, logger, version).Register(mux)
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
