// Package server is the HTTP interface.
package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/b2pacific/rulebreaker/examples"
	"github.com/b2pacific/rulebreaker/internal/assist"
	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/probe"
	"github.com/b2pacific/rulebreaker/internal/service"
	"github.com/b2pacific/rulebreaker/internal/store"
)

// Server answers requests.
type Server struct {
	Service *service.Service
	Probe   probe.Options
	Model   assist.Model      // nil without a helper
	Tokens  map[string]string // name by token; empty means that only this computer may connect
	UI      fs.FS
	Log     *slog.Logger

	heavy chan struct{} // limits checks, backtests and questions to a model
}

type handler func(w http.ResponseWriter, r *http.Request, who string) (any, error)

const (
	small = 1 << 20
	large = 64 << 20
)

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	s.heavy = make(chan struct{}, 2)
	mux := http.NewServeMux()
	add := func(pattern string, limit int64, h handler) { mux.Handle(pattern, s.wrap(limit, h)) }

	add("GET /api/info", small, s.info)
	add("GET /api/examples", small, s.examples)
	add("POST /api/parse", small, s.parse)
	add("POST /api/print", small, s.print)
	add("POST /api/suggest", small, s.suggest)
	add("POST /api/try", small, s.try)
	add("POST /api/check", small, s.check)
	add("POST /api/compare", small, s.compare)
	add("POST /api/assist", small, s.assist)

	add("GET /api/projects", small, func(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
		return s.Service.Store.Projects(r.Context())
	})
	add("POST /api/projects", small, s.createProject)
	add("GET /api/projects/{project}", small, func(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
		return s.Service.Store.Project(r.Context(), r.PathValue("project"))
	})
	add("GET /api/projects/{project}/versions", small, func(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
		return s.Service.Store.Versions(r.Context(), r.PathValue("project"))
	})
	add("POST /api/projects/{project}/versions", small, s.save)
	add("POST /api/projects/{project}/versions/{number}/approve", small, func(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
		n, err := strconv.Atoi(r.PathValue("number"))
		if err != nil {
			return nil, store.ErrNotFound
		}
		return ok{true}, s.Service.Approve(r.Context(), r.PathValue("project"), n, who)
	})
	add("PUT /api/projects/{project}/live", small, s.choose(s.Service.GoLive))
	add("PUT /api/projects/{project}/silent", small, s.choose(s.Service.Watch))
	add("PUT /api/projects/{project}/webhook", small, s.webhook)
	add("GET /api/projects/{project}/secret", small, s.secret)
	add("GET /api/projects/{project}/log", small, func(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
		return s.Service.Store.Log(r.Context(), r.PathValue("project"), 200)
	})
	add("GET /api/projects/{project}/events", small, s.events)
	add("POST /api/projects/{project}/events", small, s.decide)
	add("POST /api/projects/{project}/backtest", large, s.backtest)

	mux.HandleFunc("GET /healthz", s.health)
	mux.Handle("/api/", s.wrap(small, func(http.ResponseWriter, *http.Request, string) (any, error) { return nil, store.ErrNotFound }))
	mux.HandleFunc("/", s.page)
	// Browsers must not send requests here from other sites.
	return http.NewCrossOriginProtection().Handler(mux)
}

type ok struct {
	OK bool `json:"ok"`
}

var errUnauthorized = errors.New("a valid token is needed")

// who names the person of a request.
func (s *Server) who(r *http.Request) (string, error) {
	if len(s.Tokens) == 0 {
		// Without tokens the server listens on this computer only. A page on
		// the internet could still point its own name here, so check the name.
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", errUnauthorized
		}
		return "you", nil
	}
	got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum, name := sha256.Sum256([]byte(got)), ""
	for token, n := range s.Tokens {
		want := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(sum[:], want[:]) == 1 {
			name = n
		}
	}
	if name == "" {
		return "", errUnauthorized
	}
	return name, nil
}

func (s *Server) wrap(limit int64, h handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		who, err := s.who(r)
		var out any
		if err == nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			out, err = h(w, r, who)
		}
		if err != nil {
			s.fail(w, r, err)
		} else if out != nil {
			send(w, http.StatusOK, out)
		}
	})
}

func send(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(b, '\n')) // the client may be gone
}

type failure struct {
	Error    string        `json:"error"`
	Problems lang.Problems `json:"problems,omitempty"`
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, f := http.StatusInternalServerError, failure{Error: err.Error()}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, errUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, store.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, store.ErrExists), errors.Is(err, service.ErrNoRules):
		status = http.StatusConflict
	case errors.Is(err, service.ErrRefused):
		status = http.StatusForbidden
	case errors.As(err, &f.Problems), errors.Is(err, engine.ErrEvent), errors.Is(err, service.ErrInvalid):
		status = http.StatusUnprocessableEntity
	case errors.As(err, &tooLarge):
		status = http.StatusRequestEntityTooLarge
	case errors.Is(err, errBody):
		status = http.StatusBadRequest
	case errors.Is(err, probe.ErrNoSolver), errors.Is(err, errNoModel):
		status = http.StatusNotImplemented
	case errors.Is(err, assist.ErrAnswer):
		status = http.StatusBadGateway
	case r.Context().Err() != nil:
		return // the client is gone
	default:
		s.Log.Error("request failed", "path", r.URL.Path, "error", err)
		if errors.Is(err, context.DeadlineExceeded) {
			status, f.Error = http.StatusGatewayTimeout, "this took too long"
		}
	}
	send(w, status, f)
}

var (
	errBody    = errors.New("the request cannot be read")
	errNoModel = errors.New("no model is set up; start with --model, for example --model ollama:qwen3:14b")
)

func read(r *http.Request, v any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return err
		}
		return fmt.Errorf("%w: %w", errBody, err)
	}
	return nil
}

// busy waits for one of the few places for heavy work.
func (s *Server) busy(ctx context.Context) (func(), error) {
	select {
	case s.heavy <- struct{}{}:
		return func() { <-s.heavy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if db, isDB := s.Service.Store.(interface{ Alive(context.Context) error }); isDB {
		if err := db.Alive(ctx); err != nil {
			s.Log.Error("the database is gone", "error", err)
			http.Error(w, "the database is gone", http.StatusServiceUnavailable)
			return
		}
	}
	_, _ = w.Write([]byte("ok\n"))
}

func (s *Server) info(_ http.ResponseWriter, _ *http.Request, who string) (any, error) {
	model := ""
	if s.Model != nil {
		model = s.Model.Name()
	}
	return map[string]any{"who": who, "model": model, "solver": probe.Available(s.Probe.Solver) == nil, "twoPeople": s.Service.TwoPeople}, nil
}

func (s *Server) examples(http.ResponseWriter, *http.Request, string) (any, error) {
	out := map[string]string{}
	entries, err := examples.Files.ReadDir(".")
	for _, e := range entries {
		b, err := examples.Files.ReadFile(e.Name())
		if err != nil {
			return nil, err
		}
		out[strings.TrimSuffix(e.Name(), ".rules")] = string(b)
	}
	return out, err
}

type sourceRequest struct {
	Source string `json:"source"`
}

func (s *Server) parse(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in sourceRequest
	if err := read(r, &in); err != nil {
		return nil, err
	}
	p, err := lang.Load(in.Source)
	problems := lang.Problems{}
	if err != nil && !errors.As(err, &problems) {
		return nil, err
	}
	return map[string]any{"file": p.File, "problems": problems}, nil
}

// print writes one declaration, so that an editor can change it without
// knowing the grammar.
func (s *Server) print(_ http.ResponseWriter, r *http.Request, _ string) (out any, err error) {
	var in struct {
		Event   *lang.Event   `json:"event"`
		Outcome *lang.Outcome `json:"outcome"`
		List    *lang.List    `json:"list"`
		Rule    *lang.Rule    `json:"rule"`
		Table   *lang.Table   `json:"table"`
		Promise *lang.Promise `json:"promise"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	// What an editor sends can have holes that the parser never leaves.
	defer func() {
		if recover() != nil {
			out, err = nil, fmt.Errorf("%w: the declaration is not complete", errBody)
		}
	}()
	text := ""
	switch {
	case in.Event != nil:
		text = in.Event.String()
	case in.Outcome != nil:
		text = in.Outcome.String()
	case in.List != nil:
		text = in.List.String()
	case in.Rule != nil:
		text = in.Rule.String()
	case in.Table != nil:
		text = in.Table.String()
	case in.Promise != nil:
		text = in.Promise.String()
	default:
		return nil, fmt.Errorf("%w: nothing to print", errBody)
	}
	return map[string]string{"text": text}, nil
}

func (s *Server) suggest(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in struct {
		Name    string           `json:"name"`
		Samples []map[string]any `json:"samples"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if !lang.IsName(in.Name) {
		return nil, fmt.Errorf("%w: %q cannot be the name of an event", service.ErrInvalid, in.Name)
	}
	return map[string]string{"text": service.Suggest(in.Name, in.Samples)}, nil
}

func (s *Server) try(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in struct {
		Source string            `json:"source"`
		Events []json.RawMessage `json:"events"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	p, err := lang.Load(in.Source)
	if err != nil {
		return nil, err
	}
	return s.Service.Try(p, in.Events)
}

// check answers with a line of JSON for each step of the work, and with the
// results in the last line.
func (s *Server) check(w http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in sourceRequest
	if err := read(r, &in); err != nil {
		return nil, err
	}
	p, err := lang.Load(in.Source)
	if err != nil {
		return nil, err
	}
	return s.stream(w, r, func(ctx context.Context, o probe.Options) ([]probe.Result, error) { return probe.Check(ctx, p, o) })
}

func (s *Server) compare(w http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in struct {
		Before string `json:"before"`
		After  string `json:"after"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	before, err := lang.Load(in.Before)
	if err != nil {
		return nil, err
	}
	after, err := lang.Load(in.After)
	if err != nil {
		return nil, err
	}
	return s.stream(w, r, func(ctx context.Context, o probe.Options) ([]probe.Result, error) {
		return probe.Compare(ctx, before, after, o)
	})
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request, work func(context.Context, probe.Options) ([]probe.Result, error)) (any, error) {
	if err := probe.Available(s.Probe.Solver); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	free, err := s.busy(ctx)
	if err != nil {
		return nil, err
	}
	defer free()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	enc, flush := json.NewEncoder(w), http.NewResponseController(w)
	line := func(v any) {
		if enc.Encode(v) == nil {
			_ = flush.Flush() // not every connection can, which only delays it
		}
	}
	o := s.Probe
	o.Progress = func(done, all int) { line(map[string]int{"done": done, "all": all}) }
	results, err := work(ctx, o)
	if err != nil {
		line(failure{Error: err.Error()})
	} else {
		line(map[string]any{"results": results})
	}
	return nil, nil
}

func (s *Server) assist(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
	if s.Model == nil {
		return nil, errNoModel
	}
	var in struct {
		Source  string `json:"source"`
		Request string `json:"request"`
		Lock    bool   `json:"lock"` // promises must stay as they are
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Request) == "" || len(in.Request) > 8000 {
		return nil, fmt.Errorf("%w: write what you want, in at most 8000 characters", service.ErrInvalid)
	}
	free, err := s.busy(r.Context())
	if err != nil {
		return nil, err
	}
	defer free()
	o := s.Probe
	o.Budget = 10 * time.Second
	h := &assist.Helper{Model: s.Model, Probe: o, Tries: 3, Lock: in.Lock}
	start := time.Now()
	p, err := h.Propose(r.Context(), in.Source, in.Request)
	s.Log.Info("asked the model", "who", who, "model", s.Model.Name(), "took", time.Since(start).Round(time.Millisecond), "error", err)
	return p, err
}

func (s *Server) createProject(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	return s.Service.CreateProject(r.Context(), in.ID, in.Name, who)
}

func (s *Server) save(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
	var in struct {
		Source string `json:"source"`
		Note   string `json:"note"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	return s.Service.Save(r.Context(), r.PathValue("project"), in.Source, in.Note, who)
}

func (s *Server) choose(f func(context.Context, string, int, string) error) handler {
	return func(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
		var in struct {
			Version *int `json:"version"`
		}
		if err := read(r, &in); err != nil {
			return nil, err
		}
		if in.Version == nil {
			return nil, fmt.Errorf("%w: version is missing; 0 means none", errBody)
		}
		return ok{true}, f(r.Context(), r.PathValue("project"), *in.Version, who)
	}
}

func (s *Server) webhook(_ http.ResponseWriter, r *http.Request, who string) (any, error) {
	var in struct {
		URL string `json:"url"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	return ok{true}, s.Service.SetWebhook(r.Context(), r.PathValue("project"), in.URL, who)
}

func (s *Server) secret(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	p, err := s.Service.Store.Project(r.Context(), r.PathValue("project"))
	return map[string]string{"secret": p.Secret}, err
}

func (s *Server) events(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	q := r.URL.Query()
	f := store.Filter{Outcome: q.Get("outcome"), Limit: 100}
	for name, to := range map[string]func(int64){"before": func(n int64) { f.Before = n }, "limit": func(n int64) { f.Limit = int(min(max(n, 1), 500)) }} {
		if v := q.Get(name); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: %s must be a number", errBody, name)
			}
			to(n)
		}
	}
	return s.Service.Store.Events(r.Context(), r.PathValue("project"), f)
}

func (s *Server) decide(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var body json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: %w", errBody, err)
	}
	return s.Service.Decide(r.Context(), r.PathValue("project"), body)
}

func (s *Server) backtest(_ http.ResponseWriter, r *http.Request, _ string) (any, error) {
	var in struct {
		Source string            `json:"source"`
		Before string            `json:"before"` // a source to compare with, may be empty
		From   *time.Time        `json:"from"`
		To     *time.Time        `json:"to"`
		Events []json.RawMessage `json:"events"` // instead of the stored ones
		Label  string            `json:"label"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	after, err := lang.Load(in.Source)
	if err != nil {
		return nil, err
	}
	var before *lang.Program
	if in.Before != "" {
		if before, err = lang.Load(in.Before); err != nil {
			return nil, err
		}
	}
	past := service.Past{Project: r.PathValue("project"), To: time.UnixMilli(math.MaxInt64/1_000_000).AddDate(200, 0, 0), Events: in.Events, Label: in.Label}
	if in.From != nil {
		past.From = *in.From
	}
	if in.To != nil {
		past.To = *in.To
	}
	if _, err := s.Service.Store.Project(r.Context(), past.Project); err != nil {
		return nil, err
	}
	free, err := s.busy(r.Context())
	if err != nil {
		return nil, err
	}
	defer free()
	return s.Service.Backtest(r.Context(), before, after, past)
}

// page serves the interface. Unknown paths get the start page, which knows
// what to show.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "only GET works here", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if info, err := fs.Stat(s.UI, name); err != nil || info.IsDir() || slices.Contains([]string{"", "."}, name) {
		name = "index.html"
	}
	if name == "index.html" {
		h.Set("Cache-Control", "no-cache")
	} else if strings.HasPrefix(name, "assets/") { // their names change with their content
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	if _, err := fs.Stat(s.UI, name); err != nil {
		http.Error(w, "The interface is not built. Run \"make ui\" and build again.", http.StatusNotFound)
		return
	}
	http.ServeFileFS(w, r, s.UI, name) // #nosec G703 -- the files are inside the program
}
