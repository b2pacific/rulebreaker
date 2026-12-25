package engine

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// Given is an outcome that a rule decided.
type Given struct {
	Outcome string   `json:"outcome"`
	Values  []Value  `json:"values,omitempty"`
	Rule    string   `json:"rule"`
	Note    string   `json:"note,omitempty"`
	Why     []Fact   `json:"why,omitempty"`
	Also    []string `json:"also,omitempty"` // other rules that gave the same outcome
}

// Fact is a condition that held, with the value that made it hold.
type Fact struct {
	Condition string `json:"condition"`
	Value     *Value `json:"value,omitempty"`
}

// Decision is the answer to one event.
type Decision struct {
	At       time.Time        `json:"at"`                 // when the event counted
	Late     bool             `json:"late,omitempty"`     // a newer event came before it
	Given    []Given          `json:"given"`              // strongest first
	Dropped  []string         `json:"dropped,omitempty"`  // outcomes that a stronger one excludes
	Broken   []string         `json:"broken,omitempty"`   // promises that this event broke
	Problems []string         `json:"problems,omitempty"` // rules that could not give their outcome
	Values   map[string]Value `json:"values,omitempty"`   // of each "most"
	Matched  []string         `json:"-"`                  // rules whose condition held
}

// Has reports whether an outcome was given.
func (d *Decision) Has(outcome string) bool {
	return slices.ContainsFunc(d.Given, func(g Given) bool { return g.Outcome == outcome })
}

// Engine keeps the state of one program. It is safe for concurrent use.
type Engine struct {
	Program *lang.Program

	mu       sync.Mutex
	clock    int64
	streams  map[string]*stream
	order    []*stream
	rules    map[string][]*rule // by event
	promises map[string][]promise
	since    int // events since old groups were removed
}

type rule struct {
	*lang.Rule
	when    eval
	args    []eval
	outcome *lang.Outcome
	facts   []fact
}

type fact struct {
	e    *lang.Expr
	test eval
	left eval
}

type promise struct {
	*lang.Promise
	eval eval
}

// New prepares a program.
func New(p *lang.Program) *Engine {
	x := &Engine{Program: p, streams: map[string]*stream{}, rules: map[string][]*rule{}, promises: map[string][]promise{}}
	for _, r := range p.Rules {
		c := &rule{Rule: r, when: x.compile(r.When), outcome: p.Outcomes[r.Then.Outcome]}
		for _, a := range r.Then.Args {
			c.args = append(c.args, x.compile(a))
		}
		x.facts(c, r.When)
		x.rules[r.On] = append(x.rules[r.On], c)
	}
	for _, pr := range p.File.Promises {
		x.promises[pr.On] = append(x.promises[pr.On], promise{pr, x.compile(pr.Expr)})
	}
	return x
}

// facts lists the conditions that explain why a rule applied.
func (x *Engine) facts(r *rule, e *lang.Expr) {
	if e.Op == "and" || e.Op == "or" {
		for _, a := range e.Args {
			x.facts(r, a)
		}
		return
	}
	f := fact{e: e, test: x.compile(e)}
	if len(e.Args) == 2 && e.Args[0].Op != "num" && e.Args[0].Op != "text" {
		f.left = x.compile(e.Args[0])
	}
	r.facts = append(r.facts, f)
}

// Decide applies the rules to an event and remembers it. Time never goes
// back: an event that arrives late counts as if it happened now.
func (x *Engine) Decide(e *Event) Decision {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.clock = max(x.clock, e.At.UnixMilli())
	s := &scene{e: e, now: x.clock}
	d := Decision{At: time.UnixMilli(x.clock).UTC(), Late: x.clock > e.At.UnixMilli(), Given: []Given{}}
	matched := ""
	for _, r := range x.rules[e.Type] {
		if r.Table != "" && r.Table == matched || !r.when(s).Bool {
			continue
		}
		matched = r.Table
		d.Matched = append(d.Matched, r.Name)
		if i := slices.IndexFunc(d.Given, func(g Given) bool { return g.Outcome == r.outcome.Name }); i >= 0 {
			d.Given[i].Also = append(d.Given[i].Also, r.Name)
			continue
		}
		g := Given{Outcome: r.outcome.Name, Rule: r.Name, Note: r.Note}
		problem := ""
		for i, a := range r.args {
			v, f := a(s), r.outcome.Fields[i]
			if v.Type == "" {
				problem = fmt.Sprintf("%s: %s has no value", r.Name, f.Name)
			} else if f.Type == lang.Number {
				if err := inRange(f, v.Num); err != nil {
					problem = fmt.Sprintf("%s: %s: %v", r.Name, f.Name, err)
				}
			}
			g.Values = append(g.Values, v)
		}
		if problem != "" {
			d.Problems = append(d.Problems, problem)
			continue
		}
		for _, f := range r.facts {
			if !f.test(s).Bool {
				continue // the other half of an "or"
			}
			why := Fact{Condition: f.e.String()}
			if f.left != nil {
				v := f.left(s)
				why.Value = &v
			}
			g.Why = append(g.Why, why)
		}
		d.Given = append(d.Given, g)
	}
	x.settle(&d)
	x.remember(s, d.Given)
	s.decided = true
	for _, p := range x.promises[e.Type] {
		switch v := p.eval(s); {
		case p.Kind == "never" && v.Bool:
			d.Broken = append(d.Broken, p.Name)
		case p.Kind == "most" && v.Type != "":
			if d.Values == nil {
				d.Values = map[string]Value{}
			}
			d.Values[p.Name] = v
		}
	}
	return d
}

// settle puts the strongest outcome first and drops those that it excludes.
func (x *Engine) settle(d *Decision) {
	if len(d.Given) == 0 {
		return
	}
	var kept []Given
	for _, o := range x.Program.File.Outcomes {
		i := slices.IndexFunc(d.Given, func(g Given) bool { return g.Outcome == o.Name })
		if i < 0 {
			continue
		}
		if slices.ContainsFunc(kept, func(k Given) bool { return Excludes(x.Program, k.Outcome, o.Name) }) {
			d.Dropped = append(d.Dropped, o.Name)
			continue
		}
		kept = append(kept, d.Given[i])
	}
	d.Given = kept
}

// Excludes reports whether two outcomes cannot stand together.
func Excludes(p *lang.Program, a, b string) bool {
	return slices.Contains(p.Outcomes[a].Excludes, b) || slices.Contains(p.Outcomes[b].Excludes, a)
}

// Restore puts back an event with the outcomes that it got at the time.
func (x *Engine) Restore(e *Event, given []Given) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.clock = max(x.clock, e.At.UnixMilli())
	x.remember(&scene{e: e, now: x.clock}, given)
}

func (x *Engine) remember(s *scene, given []Given) {
	s.got = nil
	for _, g := range given {
		s.got = append(s.got, g.Outcome)
	}
	groups := 0
	for _, st := range x.order {
		groups += len(st.groups)
		it := item{at: s.now}
		if st.ofGot {
			i := slices.Index(s.got, st.Stream)
			if i < 0 {
				continue
			}
			if st.index >= 0 && st.index < len(given[i].Values) {
				it.v = given[i].Values[st.index]
			}
		} else if !st.takes(s) {
			continue
		} else if st.Field != "" {
			it.v = s.e.Fields[st.Field]
		}
		key, ok := st.key(s.e)
		if !ok {
			continue
		}
		w := st.groups[key]
		if w == nil {
			w = &window{}
			st.groups[key] = w
		}
		w.drop(st.Fn, s.now-st.span)
		w.add(st.Fn, it)
	}
	s.got = nil
	// Groups that nobody asks for again would stay forever. Looking at all of
	// them now and then, less often the more there are, costs little.
	if x.since++; x.since > groups/2+1000 {
		x.since = 0
		for _, st := range x.order {
			for k, w := range st.groups {
				if w.drop(st.Fn, x.clock-st.span); w.size() == 0 {
					delete(st.groups, k)
				}
			}
		}
	}
}

// Groups is how many windows are in memory.
func (x *Engine) Groups() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	n := 0
	for _, st := range x.order {
		n += len(st.groups)
	}
	return n
}

// Memory is the longest window of a program: older events do not matter.
func Memory(p *lang.Program) time.Duration {
	var most time.Duration
	look := func(e *lang.Expr) {
		e.Walk(func(e *lang.Expr) {
			if e.Op == "agg" {
				most = max(most, e.Agg.Window.Duration())
			}
		})
	}
	for _, r := range p.Rules {
		look(r.When)
		for _, a := range r.Then.Args {
			look(a)
		}
	}
	for _, pr := range p.File.Promises {
		look(pr.Expr)
	}
	return most
}
