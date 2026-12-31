// Package service connects the rules, the engine, the solver and the store.
package service

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/store"
)

// Errors that callers tell apart.
var (
	ErrInvalid = errors.New("invalid")
	ErrRefused = errors.New("refused")
	ErrNoRules = errors.New("no version is live")
)

// Service is safe for concurrent use.
type Service struct {
	Store store.Store
	Now   func() time.Time
	// TwoPeople means that the author of a version cannot approve it.
	TwoPeople bool

	mu     sync.Mutex
	states map[string]*state
}

// state is the running part of a project. Its lock is held from the decision
// until the event is stored, so that the stored order is the order in which
// events were decided.
type state struct {
	sync.Mutex
	loaded  bool
	project store.Project
	live    *engine.Engine
	silent  *engine.Engine
}

// New returns a service on a store.
func New(s store.Store) *Service {
	return &Service{Store: s, Now: time.Now, states: map[string]*state{}}
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// CreateProject makes an empty project.
func (s *Service) CreateProject(ctx context.Context, id, name, who string) (store.Project, error) {
	if !validID.MatchString(id) {
		return store.Project{}, fmt.Errorf("%w: a project id has small letters, digits and dashes, at most 40", ErrInvalid)
	}
	if name = strings.TrimSpace(name); name == "" {
		name = id
	}
	p := store.Project{ID: id, Name: name, Created: s.Now().UTC().Truncate(time.Millisecond), Secret: rand.Text()}
	if err := s.Store.CreateProject(ctx, p); err != nil {
		return p, err
	}
	return p, s.Store.UpdateProject(ctx, p, s.entry(who, "created the project"))
}

func (s *Service) entry(who, what string) store.Entry {
	return store.Entry{At: s.Now().UTC(), Who: who, What: what}
}

// Save checks and stores a new version. It does not run yet.
func (s *Service) Save(ctx context.Context, project, source, note, author string) (store.Version, error) {
	if _, err := lang.Load(source); err != nil {
		return store.Version{}, err
	}
	return s.Store.AddVersion(ctx, project, store.Version{Source: source, Note: note, Author: author, Created: s.Now().UTC().Truncate(time.Millisecond)})
}

// Approve lets a version go live.
func (s *Service) Approve(ctx context.Context, project string, number int, who string) error {
	v, err := s.Store.Version(ctx, project, number)
	if err != nil {
		return err
	}
	if s.TwoPeople && v.Author == who {
		return fmt.Errorf("%w: someone else must approve what you wrote", ErrRefused)
	}
	if err := s.Store.Approve(ctx, project, number, who, s.Now().UTC().Truncate(time.Millisecond)); err != nil {
		return err
	}
	return s.change(ctx, project, who, fmt.Sprintf("approved version %d", number), func(*store.Project) error { return nil })
}

func (s *Service) state(project string) *state {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.states[project]
	if st == nil {
		st = &state{}
		s.states[project] = st
	}
	return st
}

// finish is for writing, which must not stop halfway when the caller leaves.
func finish(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
}

// change updates a project. Its engines load again only if other versions run
// than before: loading can take long, and nothing is decided until it is done.
func (s *Service) change(ctx context.Context, project, who, what string, f func(*store.Project) error) error {
	st := s.state(project)
	st.Lock()
	defer st.Unlock()
	p, err := s.Store.Project(ctx, project)
	if err != nil {
		return err
	}
	if err := f(&p); err != nil {
		return err
	}
	ctx, cancel := finish(ctx)
	defer cancel()
	if err := s.Store.UpdateProject(ctx, p, s.entry(who, what)); err != nil {
		st.loaded = false // it may be stored all the same
		return err
	}
	st.loaded = st.loaded && p.Live == st.project.Live && p.Silent == st.project.Silent
	st.project = p
	return nil
}

// GoLive makes an approved version decide. Going back to an old one works in
// the same way. Version 0 stops deciding.
func (s *Service) GoLive(ctx context.Context, project string, number int, who string) error {
	what := fmt.Sprintf("made version %d live", number)
	if number == 0 {
		what = "stopped the rules"
	} else if v, err := s.Store.Version(ctx, project, number); err != nil {
		return err
	} else if v.Approved == nil {
		return fmt.Errorf("%w: version %d is not approved", ErrRefused, number)
	}
	return s.change(ctx, project, who, what, func(p *store.Project) error {
		if p.Live = number; p.Silent == number {
			p.Silent = 0
		}
		return nil
	})
}

// Watch lets a version decide silently next to the live one. Version 0 stops
// it. It needs no approval, as nothing acts on its decisions.
func (s *Service) Watch(ctx context.Context, project string, number int, who string) error {
	what := fmt.Sprintf("started a silent run of version %d", number)
	if number == 0 {
		what = "stopped the silent run"
	} else if _, err := s.Store.Version(ctx, project, number); err != nil {
		return err
	}
	return s.change(ctx, project, who, what, func(p *store.Project) error {
		if number != 0 && (p.Live == 0 || p.Live == number) {
			return fmt.Errorf("%w: a silent run needs another version that is live", ErrRefused)
		}
		p.Silent = number
		return nil
	})
}

// SetWebhook changes where decisions are sent. An empty address stops it.
func (s *Service) SetWebhook(ctx context.Context, project, address, who string) error {
	if address != "" {
		u, err := url.Parse(address)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
			return fmt.Errorf("%w: the webhook must be an http or https address", ErrInvalid)
		}
	}
	return s.change(ctx, project, who, "changed the webhook", func(p *store.Project) error { p.Webhook = address; return nil })
}

func (s *Service) engine(ctx context.Context, project string, number int) (*engine.Engine, error) {
	if number == 0 {
		return nil, nil
	}
	v, err := s.Store.Version(ctx, project, number)
	if err != nil {
		return nil, err
	}
	p, err := lang.Load(v.Source)
	if err != nil {
		return nil, fmt.Errorf("version %d: %w", number, err)
	}
	return engine.New(p), nil
}

// load prepares the engines from the stored events, with the outcomes that
// were decided at the time.
func (s *Service) load(ctx context.Context, project string, st *state) error {
	var err error
	if st.project, err = s.Store.Project(ctx, project); err != nil {
		return err
	}
	if st.live, err = s.engine(ctx, project, st.project.Live); err != nil {
		return err
	}
	if st.silent, err = s.engine(ctx, project, st.project.Silent); err != nil {
		return err
	}
	var past time.Duration
	for _, x := range []*engine.Engine{st.live, st.silent} {
		if x != nil {
			past = max(past, engine.Memory(x.Program))
		}
	}
	// Time in a project never goes back, so the newest event ends the span.
	end := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	last, err := s.Store.Events(ctx, project, store.Filter{Limit: 1})
	if err != nil || len(last) == 0 {
		st.loaded = err == nil
		return err
	}
	err = s.Store.Each(ctx, project, last[0].At.Add(-past), end, func(e store.Event) error {
		restore(st.live, e, e.Decision)
		decision := e.Decision
		if e.Silent == st.project.Silent && e.Watched != nil {
			decision = e.Watched
		}
		restore(st.silent, e, decision)
		return nil
	})
	st.loaded = err == nil
	return err
}

func restore(x *engine.Engine, e store.Event, decision json.RawMessage) {
	if x == nil {
		return
	}
	ev, err := engine.Decode(x.Program, e.Body, e.At)
	if err != nil {
		return // this version does not know such events
	}
	ev.At = e.At
	var d struct {
		Given []struct {
			Outcome string
			Values  []engine.Value
		}
	}
	if json.Unmarshal(decision, &d) != nil {
		return
	}
	var given []engine.Given
	for _, g := range d.Given {
		given = append(given, engine.Given{Outcome: g.Outcome, Values: g.Values})
	}
	x.Restore(ev, given)
}

// Answer is what the sender of an event gets back.
type Answer struct {
	Seq      int64           `json:"seq"`
	ID       string          `json:"id,omitempty"`
	Version  int             `json:"version"`
	Again    bool            `json:"again,omitempty"` // the event was known, this is its first decision
	Decision json.RawMessage `json:"decision"`
}

// Decide decides one event with the live version and stores it.
func (s *Service) Decide(ctx context.Context, project string, body []byte) (Answer, error) {
	if !validID.MatchString(project) {
		return Answer{}, store.ErrNotFound // a database may not even be able to look it up
	}
	st := s.state(project)
	st.Lock()
	defer st.Unlock()
	if !st.loaded {
		// This goes on when the caller leaves. Otherwise callers with little
		// patience would each begin again, and none would ever get an answer.
		if err := s.load(context.WithoutCancel(ctx), project, st); err != nil {
			return Answer{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Answer{}, err // the caller left while it waited
	}
	if st.live == nil {
		return Answer{}, ErrNoRules
	}
	now := s.Now()
	e, err := engine.Decode(st.live.Program, body, now)
	if err != nil {
		return Answer{}, err
	}
	if e.At.After(now.Add(time.Minute)) {
		return Answer{}, fmt.Errorf("%w: the time %s is in the future", engine.ErrEvent, e.At.Format(time.RFC3339))
	}
	if e.ID != "" {
		if old, err := s.Store.EventByID(ctx, project, e.ID); err == nil {
			return Answer{Seq: old.Seq, ID: old.ID, Version: old.Version, Again: true, Decision: old.Decision}, nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return Answer{}, err
		}
	}
	d := st.live.Decide(e)
	out := store.Event{ID: e.ID, At: d.At, Version: st.project.Live, Silent: st.project.Silent}
	for _, g := range d.Given {
		out.Outcomes = append(out.Outcomes, g.Outcome)
	}
	if out.Body, err = json.Marshal(e); err == nil {
		out.Decision, err = json.Marshal(d)
	}
	if err == nil && st.silent != nil {
		if w, e := engine.Decode(st.silent.Program, body, now); e == nil {
			w.At = d.At
			out.Watched, err = json.Marshal(st.silent.Decide(w))
		}
	}
	var message json.RawMessage
	if err == nil && st.project.Webhook != "" && len(d.Given) > 0 {
		message, err = json.Marshal(map[string]any{"project": project, "version": out.Version, "event": out.Body, "decision": out.Decision})
	}
	if err == nil {
		// The engine has counted the event, so store it even if the caller leaves.
		ctx, cancel := finish(ctx)
		out.Seq, err = s.Store.AddEvent(ctx, project, out, message)
		cancel()
	}
	if err != nil {
		// The engine remembers an event that is not stored. Start again from
		// what is stored.
		st.loaded = false
		return Answer{}, err
	}
	return Answer{Seq: out.Seq, ID: out.ID, Version: out.Version, Decision: out.Decision}, nil
}

// Step is an event and its decision, for trying rules.
type Step struct {
	Event    *engine.Event   `json:"event"`
	Decision engine.Decision `json:"decision"`
}

// Try runs events through rules without storing anything.
func (s *Service) Try(p *lang.Program, events []json.RawMessage) ([]Step, error) {
	x, out := engine.New(p), []Step{}
	for i, b := range events {
		e, err := engine.Decode(p, b, s.Now())
		if err != nil {
			return nil, fmt.Errorf("event %d: %w", i+1, err)
		}
		out = append(out, Step{e, x.Decide(e)})
	}
	return out, nil
}

// Tally counts what a version does with past events.
type Tally struct {
	Given  map[string]int `json:"given"`
	Broken map[string]int `json:"broken"`
	// With a field that says which events were really bad, the share of the
	// outcomes that hit a bad event, and the share of bad events that were hit.
	Right map[string]int `json:"right,omitempty"`
}

// Backtest is what two versions do with the same past events.
type Backtest struct {
	Events  int      `json:"events"`
	Unfit   int      `json:"unfit"` // events that a version does not know
	Bad     int      `json:"bad"`   // events that the label calls bad
	After   Tally    `json:"after"`
	Before  *Tally   `json:"before,omitempty"`
	Changed int      `json:"changed"`
	Samples []Change `json:"samples"`
}

// Change is an event that two versions decide differently.
type Change struct {
	Event  *engine.Event   `json:"event"`
	Before engine.Decision `json:"before"`
	After  engine.Decision `json:"after"`
}

// Past selects events for a backtest: those given, or else the stored ones.
type Past struct {
	Project  string
	From, To time.Time
	Events   []json.RawMessage
	Label    string // a yes-or-no field that is true for bad events
}

// Backtest runs past events through a version, and through an older one for
// comparison if there is one.
func (s *Service) Backtest(ctx context.Context, before, after *lang.Program, past Past) (Backtest, error) {
	tally := func() *Tally {
		return &Tally{Given: map[string]int{}, Broken: map[string]int{}, Right: map[string]int{}}
	}
	out := Backtest{Samples: []Change{}, After: *tally()}
	x := engine.New(after)
	var y *engine.Engine
	if before != nil {
		y, out.Before = engine.New(before), tally()
	}
	count := func(t *Tally, d engine.Decision, bad bool) string {
		names := []string{}
		for _, g := range d.Given {
			t.Given[g.Outcome]++
			if bad {
				t.Right[g.Outcome]++
			}
			v, _ := json.Marshal(g.Values)
			names = append(names, g.Outcome+string(v))
		}
		for _, b := range d.Broken {
			t.Broken[b]++
		}
		return strings.Join(names, " ")
	}
	each := func(e store.Event) error {
		if out.Events%1000 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		a, err := engine.Decode(after, e.Body, e.At)
		if err != nil {
			out.Unfit++
			return nil
		}
		var b *engine.Event
		if y != nil {
			if b, err = engine.Decode(before, e.Body, e.At); err != nil {
				out.Unfit++
				return nil
			}
		}
		out.Events++
		bad := past.Label != "" && a.Fields[past.Label].Bool
		if bad {
			out.Bad++
		}
		da := x.Decide(a)
		na := count(&out.After, da, bad)
		if y == nil {
			return nil
		}
		db := y.Decide(b)
		if count(out.Before, db, bad) != na {
			if out.Changed++; len(out.Samples) < 50 {
				out.Samples = append(out.Samples, Change{a, db, da})
			}
		}
		return nil
	}
	if past.Events == nil {
		return out, s.Store.Each(ctx, past.Project, past.From, past.To, each)
	}
	for _, b := range past.Events {
		if err := each(store.Event{Body: b, At: s.Now()}); err != nil {
			return out, err
		}
	}
	return out, nil
}
