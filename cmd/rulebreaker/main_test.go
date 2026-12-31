package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/internal/probe"
)

func file(t *testing.T, text string) string {
	name := filepath.Join(t.TempDir(), "x.rules")
	if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}

const rules = "event a { n number 0..9 whole }\noutcome o\nrule r on a when n > 5 then o\nnever x on a when n > 3 and not count(o, 1h) > 0\n"

func TestCommands(t *testing.T) {
	var b strings.Builder
	if err := run(t.Context(), []string{"fmt", file(t, rules)}, &b); err != nil || !strings.Contains(b.String(), "rule r on a\n  when n > 5\n  then o") {
		t.Errorf("%v\n%s", err, b.String())
	}
	if err := run(t.Context(), []string{"check", file(t, "event a {\nrule")}, &b); err == nil || !strings.Contains(err.Error(), "x.rules:") {
		t.Errorf("%v", err)
	}
	if err := run(t.Context(), []string{"chek"}, &b); err == nil {
		t.Error("no error")
	}
	solver := os.Getenv("Z3")
	if probe.Available(solver) != nil {
		t.Skip("no solver")
	}
	if solver == "" {
		solver = "z3"
	}
	b.Reset()
	if err := run(t.Context(), []string{"check", "-solver", solver, file(t, rules)}, &b); !errors.Is(err, errFound) || !strings.Contains(b.String(), "09:00:00 a n=") {
		t.Errorf("%v\n%s", err, b.String())
	}
	b.Reset()
	hard := "event a { n number 0..9\n m number 0..9 }\noutcome o\nrule r on a when n > 5 then o\nnever x on a when n * m > 80\n"
	if err := run(t.Context(), []string{"check", "-solver", solver, file(t, hard)}, &b); !errors.Is(err, errFound) || !strings.Contains(b.String(), "skipped  promise   x: Not checked") {
		t.Errorf("a promise that is not checked must not pass: %v\n%s", err, b.String())
	}
	b.Reset()
	if err := run(t.Context(), []string{"compare", "-solver", solver, file(t, rules), file(t, strings.Replace(rules, "n > 5", "n >= 5", 1))}, &b); err != nil || !strings.Contains(b.String(), "a n=5 -> o (old version: nothing)") {
		t.Errorf("%v\n%s", err, b.String())
	}
}

func TestTokens(t *testing.T) {
	long := "0123456789abcdef"
	if m, n, err := parseTokens("ann:" + long + ", bob:x" + long); err != nil || n != 2 || m["x"+long] != "bob" {
		t.Errorf("%v %d %v", m, n, err)
	}
	for _, bad := range []string{"ann", "ann:short", ":" + long, "a:" + long + ",b:" + long} {
		if _, _, err := parseTokens(bad); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	for a, want := range map[string]bool{"127.0.0.1:1": true, "localhost:1": true, "[::1]:1": true, ":1": false, "0.0.0.0:1": false, "example.com:1": false} {
		if loopback(a) != want {
			t.Errorf("%s: want %v", a, want)
		}
	}
	t.Setenv("RULEBREAKER_TOKENS", "")
	if err := run(t.Context(), []string{"serve", "-listen", "0.0.0.0:0"}, io.Discard); err == nil || !strings.Contains(err.Error(), "RULEBREAKER_TOKENS") {
		t.Errorf("%v", err)
	}
}

func TestServe(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("KAFKA_BROKERS", "")
	t.Setenv("RULEBREAKER_TOKENS", "")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx, []string{"serve", "-listen", "127.0.0.1:48088"}, io.Discard) }()
	ok := false
	for range 50 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:48088/healthz", nil)
		if res, err := http.DefaultClient.Do(req); err == nil {
			ok = res.StatusCode == http.StatusOK
			res.Body.Close()
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	if err := <-done; !ok || err != nil {
		t.Errorf("ok = %v, %v", ok, err)
	}
}
