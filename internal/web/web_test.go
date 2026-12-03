package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBoardServed(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cases := map[string]string{
		"/":                  "<title>AI Task Board</title>",
		"/login":             "Вход",
		"/static/js/api.js":  "X-CSRF-Token",
		"/static/js/main.js": "/auth/me",
		"/static/style.css":  "prefers-color-scheme: dark",
	}
	for path, want := range cases {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(body), want) {
			t.Errorf("%s: %d, missing %q", path, resp.StatusCode, want)
		}
	}
	resp, _ := http.Get(srv.URL + "/nope")
	if resp.StatusCode != 404 {
		t.Errorf("unknown path: %d", resp.StatusCode)
	}
	_ = resp.Body.Close()
}
