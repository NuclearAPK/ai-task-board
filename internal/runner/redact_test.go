package runner

import (
	"strings"
	"testing"
)

// AC-B4
func TestRedactor(t *testing.T) {
	t.Setenv("MY_SERVICE_API_KEY", "super-secret-value-123")
	t.Setenv("HOME_DIR_PLAIN", "plain-value-should-stay")
	r := NewRedactor("tb_runnertokenvalue1234567890ABCDEF")

	gh := "ghp_" + strings.Repeat("a", 36)
	cases := map[string]string{
		"token " + gh + " leaked":                      "token [REDACTED] leaked",
		"key=super-secret-value-123":                   "key=[REDACTED]",
		"auth: tb_runnertokenvalue1234567890ABCDEF ok": "auth: [REDACTED] ok",
		"Authorization: Bearer abcdefghijklmnop123456": "Authorization: [REDACTED]",
		"export OPENAI=sk-proj-abcdefghijklmnopqrstuv": "export OPENAI=[REDACTED]",
		"aws AKIAABCDEFGHIJKLMNOP":                     "aws [REDACTED]",
		"value plain-value-should-stay":                "value plain-value-should-stay",
		"nothing secret here":                          "nothing secret here",
	}
	for in, want := range cases {
		if got := r.String(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}

	p := r.Payload(map[string]any{
		"output": "found " + gh,
		"nested": map[string]any{"list": []any{"x", "github_pat_" + strings.Repeat("b", 30)}},
		"n":      3,
	})
	if strings.Contains(p["output"].(string), "ghp_") {
		t.Fatal("payload string not redacted")
	}
	list := p["nested"].(map[string]any)["list"].([]any)
	if list[1] != Redacted || p["n"] != 3 {
		t.Fatalf("%+v", p)
	}

	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\ndef\n-----END OPENSSH PRIVATE KEY-----"
	if got := r.String("cat id: " + key); got != "cat id: [REDACTED]" {
		t.Fatal(got)
	}
}
