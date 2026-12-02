package config

import (
	"errors"
	"path/filepath"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestCheckLoopback(t *testing.T) {
	cases := []struct {
		addr  string
		allow bool
		ok    bool
	}{
		{"127.0.0.1:1940", false, true},
		{"[::1]:1940", false, true},
		{"localhost:1940", false, true},
		{"0.0.0.0:1940", false, false}, // AC-10
		{"192.168.1.5:1940", false, false},
		{":1940", false, false},
		{"0.0.0.0:1940", true, true},
	}
	for _, c := range cases {
		err := CheckLoopback(c.addr, c.allow)
		if (err == nil) != c.ok {
			t.Errorf("CheckLoopback(%q,%v) err=%v, want ok=%v", c.addr, c.allow, err, c.ok)
		}
	}
}

func TestLoadRejectsRemoteAddr(t *testing.T) {
	_, err := Load(nil, env(map[string]string{"TASKBOARD_ADDR": "0.0.0.0:1940", "TASKBOARD_DB": "x.db"}))
	if !errors.Is(err, ErrNonLoopback) {
		t.Fatalf("want ErrNonLoopback, got %v", err)
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{"TASKBOARD_DB": "x.db"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != DefaultAddr || cfg.JiraEnabled() {
		t.Fatalf("unexpected cfg %+v", cfg)
	}
}

func TestJiraEnabledNeedsBoth(t *testing.T) {
	cfg, err := Load(nil, env(map[string]string{
		"TASKBOARD_DB": "x.db", "TASKBOARD_JIRA_URL": "https://jira.example.com/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.JiraEnabled() {
		t.Fatal("jira must be disabled without token")
	}
	if cfg.JiraURL != "https://jira.example.com" {
		t.Fatalf("trailing slash not trimmed: %q", cfg.JiraURL)
	}
}

func TestDataDir(t *testing.T) {
	cases := []struct {
		goos string
		env  map[string]string
		want string
	}{
		{"windows", map[string]string{"AppData": `C:\Users\u\AppData\Roaming`}, filepath.Join(`C:\Users\u\AppData\Roaming`, AppName)},
		{"linux", map[string]string{"HOME": "/home/u"}, filepath.Join("/home/u", ".local", "share", AppName)},
		{"linux", map[string]string{"HOME": "/home/u", "XDG_DATA_HOME": "/data"}, filepath.Join("/data", AppName)},
		{"darwin", map[string]string{"HOME": "/Users/u"}, filepath.Join("/Users/u", "Library", "Application Support", AppName)},
	}
	for _, c := range cases {
		got, err := DataDir(c.goos, env(c.env))
		if err != nil || got != c.want {
			t.Errorf("DataDir(%s)=%q,%v want %q", c.goos, got, err, c.want)
		}
	}
	if _, err := DataDir("linux", env(nil)); err == nil {
		t.Error("want error without HOME")
	}
}
