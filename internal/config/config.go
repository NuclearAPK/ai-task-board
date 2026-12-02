// Package config resolves runtime settings from flags and environment.
package config

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// DefaultAddr is the default listen address.
const DefaultAddr = "127.0.0.1:1940"

// AppName is used for the data directory name.
const AppName = "ai-task-board"

// Config holds resolved settings.
type Config struct {
	Addr        string
	DBPath      string
	AllowRemote bool
	JiraURL     string
	JiraToken   string // never log or persist
}

// JiraEnabled reports whether Jira integration is configured.
func (c Config) JiraEnabled() bool {
	return c.JiraURL != "" && c.JiraToken != ""
}

// ErrNonLoopback is returned when the address is not loopback and remote
// access is not allowed.
var ErrNonLoopback = errors.New("listen address is not loopback; ai-task-board has no authentication, pass --allow-remote to bind anyway (not recommended)")

// Load parses args and environment. getenv is injectable for tests.
func Load(args []string, getenv func(string) string) (Config, error) {
	fs := flag.NewFlagSet(AppName, flag.ContinueOnError)
	addr := fs.String("addr", envOr(getenv, "TASKBOARD_ADDR", DefaultAddr), "listen address (env TASKBOARD_ADDR)")
	db := fs.String("db", getenv("TASKBOARD_DB"), "SQLite database path (env TASKBOARD_DB)")
	allow := fs.Bool("allow-remote", false, "allow binding to a non-loopback address")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	cfg := Config{
		Addr:        *addr,
		DBPath:      *db,
		AllowRemote: *allow,
		JiraURL:     strings.TrimRight(getenv("TASKBOARD_JIRA_URL"), "/"),
		JiraToken:   getenv("TASKBOARD_JIRA_TOKEN"),
	}

	if err := CheckLoopback(cfg.Addr, cfg.AllowRemote); err != nil {
		return Config{}, err
	}

	if cfg.DBPath == "" {
		dir, err := DataDir(runtime.GOOS, getenv)
		if err != nil {
			return Config{}, err
		}
		cfg.DBPath = filepath.Join(dir, AppName+".db")
	}
	return cfg, nil
}

// CheckLoopback fails if addr is not a loopback address and allowRemote is false.
func CheckLoopback(addr string, allowRemote bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if allowRemote {
		return nil
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return ErrNonLoopback
	}
	return nil
}

// DataDir returns the per-user data directory for goos.
func DataDir(goos string, getenv func(string) string) (string, error) {
	switch goos {
	case "windows":
		if d := getenv("AppData"); d != "" {
			return filepath.Join(d, AppName), nil
		}
	case "darwin":
		if h := getenv("HOME"); h != "" {
			return filepath.Join(h, "Library", "Application Support", AppName), nil
		}
	default:
		if d := getenv("XDG_DATA_HOME"); d != "" {
			return filepath.Join(d, AppName), nil
		}
		if h := getenv("HOME"); h != "" {
			return filepath.Join(h, ".local", "share", AppName), nil
		}
	}
	return "", fmt.Errorf("cannot resolve data directory for %s; set TASKBOARD_DB", goos)
}

func envOr(getenv func(string) string, key, def string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return def
}

// OSGetenv is os.Getenv, for wiring.
var OSGetenv = os.Getenv
