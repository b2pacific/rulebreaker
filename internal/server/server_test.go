package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/b2pacific/rulebreaker/internal/probe"
	"github.com/b2pacific/rulebreaker/internal/service"
	"github.com/b2pacific/rulebreaker/internal/store"
)

const rules = "event pay { user text\n amount number 0..1000 }\noutcome block\nrule big on pay when amount > 500 then block\nnever huge on pay when amount > 400 and not count(block by user, 1h) > 0\n"

type client struct {
	t   *testing.T
	url string
}

func start(t *testing.T, tokens map[string]string, model *fake) client {
	s := &Server{Service: service.New(store.NewMemory()), Probe: probe.Options{Solver: os.Getenv("Z3"), Budget: 5 * time.Second}, Tokens: tokens, Log: slog.New(slog.DiscardHandler),
		UI: fstest.MapFS{"index.html": {Data: []byte("<p>start")}, "assets/a.js": {Data: []byte("1")}}}
	if model != nil {
		s.Model = model
	}
	s.Service.TwoPeople = len(tokens) > 1
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return client{t, srv.URL}
}

type fake struct{}

func (*fake) Name() string { return "fake" }

func (*fake) Answer(context.Context, string, []string) (string, error) {
	return "I lower the limit.\n```rules\nrule big on pay when amount > 400 then block\n```", nil
}

func (c client) do(method, path, token, body string, change ...func(*http.Request)) (int, string) {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.url+path, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for _, f := range change {
		f(req)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func src(source string) string {
	b, _ := json.Marshal(map[string]string{"source": source})
	return string(b)
}

func TestFlow(t *testing.T) {
	c := start(t, map[string]string{"a1": "ann", "b1": "bob"}, &fake{})
	for _, x := range []struct {
		method, path, token, body string
		status                    int
		want                      string
	}{
		{"GET", "/api/projects", "", "", 401, "token"},
		{"GET", "/api/projects", "a2", "", 401, "token"},
		{"GET", "/api/info", "a1", "", 200, `"who":"ann"`},
		{"GET", "/api/examples", "a1", "", 200, "outcome shutdown"},
		{"POST", "/api/projects", "a1", `{"id":"p","name":"Pay"}`, 200, `"name":"Pay"`},
		{"POST", "/api/projects", "a1", `{"id":"p"}`, 409, "exists"},
		{"POST", "/api/projects", "a1", `{"id":"P"}`, 422, "small letters"},
		{"POST", "/api/projects", "a1", `{"idd":"P"}`, 400, "unknown field"},
		{"GET", "/api/projects/q", "a1", "", 404, "not found"},
		{"GET", "/api/nothing", "a1", "", 404, "not found"},
		{"POST", "/api/projects/p/events", "a1", `{"type":"pay","fields":{"user":"u","amount":1}}`, 409, "no version is live"},
		{"POST", "/api/projects/p/versions", "a1", src("rule"), 422, `"line":1`},
		{"POST", "/api/projects/p/versions", "a1", src(rules), 200, `"number":1`},
		{"PUT", "/api/projects/p/live", "a1", `{"version":1}`, 403, "not approved"},
		{"POST", "/api/projects/p/versions/1/approve", "a1", "", 403, "someone else"},
		{"POST", "/api/projects/p/versions/x/approve", "b1", "", 404, "not found"},
		{"POST", "/api/projects/p/versions/1/approve", "b1", "", 200, "true"},
		{"PUT", "/api/projects/p/live", "a1", `{}`, 400, "version is missing"},
		{"PUT", "/api/projects/p/live", "a1", `{"version":1}`, 200, "true"},
		{"POST", "/api/projects/p/events", "a1", `{"id":"e1","type":"pay","fields":{"user":"u","amount":501}}`, 200, `"outcome":"block"`},
		{"POST", "/api/projects/p/events", "a1", `{"id":"e1","type":"pay","fields":{"user":"u","amount":1}}`, 200, `"again":true`},
		{"POST", "/api/projects/p/events", "a1", `{"type":"pay","fields":{"user":"u"}}`, 422, "amount is missing"},
		{"POST", "/api/projects/p/events", "a1", `nonsense`, 400, "cannot be read"},
		{"GET", "/api/projects/p/events?outcome=block", "a1", "", 200, `"seq":1`},
		{"GET", "/api/projects/p/events?before=x", "a1", "", 400, "must be a number"},
		{"POST", "/api/projects/p/backtest", "a1", src(rules), 200, `"events":1,`},
		{"GET", "/api/projects/p/log", "a1", "", 200, `"who":"bob","what":"approved version 1"`},
		{"PUT", "/api/projects/p/webhook", "a1", `{"url":"file:///etc/passwd"}`, 422, "http"},
		{"POST", "/api/parse", "a1", src(rules + "rule x on"), 200, `"problems":[{"line":6`},
		{"POST", "/api/print", "a1", `{"rule":{"name":"r","on":"pay","when":{"op":">","args":[{"op":"field","text":"amount"},{"op":"num","num":5}]},"then":{"outcome":"block"}}}`, 200, `when amount \u003e 5\n`},
		{"POST", "/api/print", "a1", `{"rule":{"name":"r","on":"pay","when":{"op":"agg"},"then":{"outcome":"block"}}}`, 400, "not complete"},
		{"POST", "/api/print", "a1", `{}`, 400, "nothing"},
		{"POST", "/api/suggest", "a1", `{"name":"x","samples":[{"a":1.5}]}`, 200, "a number"},
		{"POST", "/api/suggest", "a1", `{"name":"when","samples":[]}`, 422, "cannot be the name"},
		{"POST", "/api/try", "a1", `{"source":"event a { b bool }\noutcome o\nrule r on a when b then o","events":[{"type":"a","fields":{"b":true}}]}`, 200, `"rule":"r"`},
		{"POST", "/api/parse", "a1", src(strings.Repeat("x", 1<<20)), 413, "too large"},
		{"POST", "/api/assist", "a1", `{"source":"","request":" "}`, 422, "write what you want"},
	} {
		if status, got := c.do(x.method, x.path, x.token, x.body); status != x.status || !strings.Contains(got, x.want) {
			t.Errorf("%s %s %.80s = %d %.300s, want %d %s", x.method, x.path, x.body, status, got, x.status, x.want)
		}
	}
	if _, got := c.do("GET", "/api/projects/p", "a1", ""); strings.Contains(got, "secret") {
		t.Errorf("the secret does not belong here: %s", got)
	}
}

func TestSolver(t *testing.T) {
	c := start(t, nil, &fake{})
	if probe.Available(os.Getenv("Z3")) != nil {
		if status, got := c.do("POST", "/api/check", "", src(rules)); status != 501 || !strings.Contains(got, "brew install") {
			t.Errorf("%d %s", status, got)
		}
		t.Skip("no solver")
	}
	status, got := c.do("POST", "/api/check", "", src(rules))
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if status != 200 || !strings.HasPrefix(lines[0], `{"all":2,"done":1}`) || !strings.Contains(lines[len(lines)-1], "can be broken with one event") {
		t.Errorf("%d %s", status, got)
	}
	both, _ := json.Marshal(map[string]string{"before": rules, "after": strings.Replace(rules, "> 500", "> 600", 1)})
	if status, got := c.do("POST", "/api/compare", "", string(both)); status != 200 || !strings.Contains(got, "only with the old version") {
		t.Errorf("%d %s", status, got)
	}
	ask, _ := json.Marshal(map[string]string{"source": rules, "request": "be stricter"})
	if status, got := c.do("POST", "/api/assist", "", string(ask)); status != 200 || !strings.Contains(got, `"changed":["big"]`) || !strings.Contains(got, `"broken":[]`) {
		t.Errorf("%d %s", status, got)
	}
}

func TestOtherSites(t *testing.T) {
	c := start(t, nil, nil)
	host := func(h string) func(*http.Request) { return func(r *http.Request) { r.Host = h } }
	if status, _ := c.do("GET", "/api/projects", "", "", host("evil.example")); status != 401 {
		t.Errorf("a name that leads here got %d", status)
	}
	for _, h := range []string{"localhost:1", "127.0.0.1", "[::1]:8080"} {
		if status, _ := c.do("GET", "/api/projects", "", "", host(h)); status != 200 {
			t.Errorf("%s got %d", h, status)
		}
	}
	cross := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
	if status, _ := c.do("POST", "/api/projects", "", `{"id":"x"}`, cross); status != 403 {
		t.Errorf("a request from another site got %d", status)
	}
}

func TestPages(t *testing.T) {
	c := start(t, map[string]string{"a": "ann"}, nil)
	for path, want := range map[string]string{"/": "<p>start", "/p/x": "<p>start", "/assets/a.js": "1", "/healthz": "ok\n", "/assets/../../server.go": "<p>start"} {
		if status, got := c.do("GET", path, "", ""); status != 200 || got != want {
			t.Errorf("%s: %d %q", path, status, got)
		}
	}
	if status, got := c.do("POST", "/api/assist", "a", "{}"); status != 501 || !strings.Contains(got, "--model") {
		t.Errorf("%d %s", status, got)
	}
}
