package probe

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
)

// Level says how much a result matters.
type Level string

// The levels, worst first.
const (
	Problem Level = "problem" // a promise can be broken
	Warning Level = "warning" // probably a mistake
	Info    Level = "info"    // worth knowing
	OK      Level = "ok"
	Skipped Level = "skipped" // could not be checked
)

// Result is what one check found.
type Result struct {
	Check   string    `json:"check"` // promise, most, rule, conflict, gap or change
	Name    string    `json:"name"`
	Level   Level     `json:"level"`
	Proven  bool      `json:"proven"` // holds for sequences of any length
	UpTo    int       `json:"upTo,omitempty"`
	Message string    `json:"message"`
	Most    *lang.Num `json:"most,omitempty"`
	Trace   []Step    `json:"trace,omitempty"`
	Took    string    `json:"took"`
}

// Unchecked says that nothing is known about a promise, so it may be broken.
func (r Result) Unchecked() bool { return r.Check == "promise" && r.Level == Skipped }

// Step is one event of an example and what the rules decided.
type Step struct {
	Event    *engine.Event    `json:"event"`
	Decision engine.Decision  `json:"decision"`
	Before   *engine.Decision `json:"before,omitempty"` // by the old version
}

// Options limits the work.
type Options struct {
	Solver string        // path of z3
	Events int           // longest sequence to try
	Budget time.Duration // for each check
	// Progress is called after each check. It may be nil.
	Progress func(done, all int)
}

func (o Options) fill() Options {
	if o.Solver == "" {
		o.Solver = "z3"
	}
	if o.Events == 0 {
		o.Events = 25
	}
	if o.Budget == 0 {
		o.Budget = 20 * time.Second
	}
	return o
}

// Available reports whether the solver can be used.
func Available(solver string) error {
	if solver == "" {
		solver = "z3"
	}
	if _, err := exec.LookPath(solver); err != nil {
		return ErrNoSolver
	}
	return nil
}

// question is one thing to look for.
type question struct {
	programs []*lang.Program // the last one is the version in question
	// goal writes the condition on event i, which is the last one.
	goal func(rs []*rules, i int) string
	// shown says that a replayed sequence shows what was looked for.
	shown func(steps []Step) bool
	// proof changes the goal and adds assumptions; nil means goal.
	proof func(rs []*rules) string
	most  func(rs []*rules, i int) string // a value to maximise, or nil
	name  string                          // of the "most" that has this value
}

type found struct {
	steps []Step
	upTo  int
}

func (q *question) write(n int, proof bool) (w *world, goal, most string, err error) {
	defer func() {
		if x := recover(); x != nil {
			u, ok := x.(unsupported)
			if !ok {
				panic(x)
			}
			err = errors.New(u.why)
		}
	}()
	w = newWorld(n, proof, q.programs...)
	var rs []*rules
	for i, p := range q.programs {
		rs = append(rs, &rules{world: w, p: p, tag: strings.Repeat("old ", len(q.programs)-1-i)})
	}
	if proof && q.proof != nil {
		return w, q.proof(rs), "", nil
	}
	goal = q.goal(rs, n-1)
	if q.most != nil {
		most = q.most(rs, n-1)
	}
	return w, goal, most, nil
}

func (q *question) prove(ctx context.Context, o Options) (bool, error) {
	w, goal, _, err := q.write(1, true)
	if err != nil {
		return false, err
	}
	w.assert("%s", goal)
	a, err := solve(ctx, o.Solver, w.out.String(), nil, min(o.Budget, 5*time.Second))
	return err == nil && a.status == "unsat", err
}

// sizes are the lengths to try. A mistake often needs just as many events as
// a number in the rules says.
func (q *question) sizes(most int) []int {
	set := map[int]bool{most: true}
	for _, n := range []int{1, 2, 3, 5, 8, 13, 21, 34, 55} {
		set[n] = true
	}
	for _, p := range q.programs {
		eachExpr(p, func(e *lang.Expr) {
			if len(e.Args) == 2 && e.Args[0].Op == "agg" && e.Args[1].Op == "num" && e.Args[1].Num%lang.One == 0 {
				n := int(e.Args[1].Num / lang.One)
				set[n], set[n+1] = true, true
			}
		})
	}
	maps.DeleteFunc(set, func(n int, _ bool) bool { return n < 1 || n > most })
	return slices.Sorted(maps.Keys(set))
}

// search tries longer and longer sequences.
func (q *question) search(ctx context.Context, o Options) (found, error) {
	f, end := found{}, time.Now().Add(o.Budget)
	for _, n := range q.sizes(o.Events) {
		left := time.Until(end)
		if left < 100*time.Millisecond {
			break
		}
		steps, status, err := q.try(ctx, o, n, left)
		if err != nil {
			return f, err
		}
		if status == "unknown" {
			break
		}
		f.upTo = n
		if status == "sat" {
			f.steps = steps
			return f, nil
		}
	}
	return f, ctx.Err()
}

func (q *question) try(ctx context.Context, o Options, n int, limit time.Duration) ([]Step, string, error) {
	w, goal, most, err := q.write(n, false)
	if err != nil {
		return nil, "", err
	}
	w.assert("%s", goal)
	if most != "" {
		fmt.Fprintf(&w.out, "(maximize %s)\n", most)
	}
	script := w.out.String()
	a, err := solve(ctx, o.Solver, script, w.names, limit)
	if err != nil || a.status != "sat" {
		if a == nil {
			a = &answer{}
		}
		return nil, a.status, err
	}
	// Whole numbers are easier to read, so prefer them.
	if most == "" {
		var whole strings.Builder
		for id, u := range w.used {
			if u.field.Type == lang.Number && !u.field.Whole {
				fmt.Fprintf(&whole, "(assert (= (mod %s %d) 0))\n", id, lang.One)
			}
		}
		if whole.Len() > 0 {
			if b, err := solve(ctx, o.Solver, script+whole.String(), w.names, min(limit, 2*time.Second)); err == nil && b.status == "sat" {
				a = b
			}
		}
	}
	events := w.trace(a)
	steps := q.replay(events)
	if !q.shown(steps) {
		return nil, "", fmt.Errorf("the solver and the engine disagree about %d events; please report this", len(events))
	}
	return q.shrink(steps), "sat", nil
}

// replay runs events through the real engine.
func (q *question) replay(events []*engine.Event) []Step {
	steps := make([]Step, len(events))
	for i, p := range q.programs {
		x := engine.New(p)
		for j, e := range events {
			d := x.Decide(e)
			steps[j].Event = e
			if i < len(q.programs)-1 {
				steps[j].Before = &d
			} else {
				steps[j].Decision = d
			}
		}
	}
	return steps
}

// shrink leaves out what the example does not need.
func (q *question) shrink(steps []Step) []Step {
	events := func() (es []*engine.Event) {
		for _, s := range steps {
			es = append(es, s.Event)
		}
		return es
	}
	better := func(es []*engine.Event) bool {
		if next := q.replay(es); q.shown(next) && (q.most == nil || q.worth(next) >= q.worth(steps)) {
			steps = next
			return true
		}
		return false
	}
	for i := len(steps) - 2; i >= 0; i-- {
		es := events()
		better(slices.Delete(es, i, i+1))
	}
	// Then make the pauses between events simple.
	for i := 1; i < len(steps); i++ {
		for _, gap := range []time.Duration{time.Second, 10 * time.Second, time.Minute, time.Hour} {
			es := events()
			old := es[i].At.Sub(es[i-1].At)
			if old == gap {
				break
			}
			for j := i; j < len(es); j++ {
				e := *es[j]
				e.At = e.At.Add(gap - old)
				es[j] = &e
			}
			if better(es) {
				break
			}
		}
	}
	// The solver may call a user "DE" because a rule has that text.
	named := map[string]bool{}
	for i := range steps {
		for f, v := range steps[i].Event.Fields {
			if name := f + "-1"; v.Type == lang.Text && !named[f] && v.Text != name && v.Text != "any" && !strings.HasPrefix(v.Text, f+"-") {
				named[f] = true
				es := events()
				for j, e := range es {
					c := *e
					c.Fields = maps.Clone(e.Fields)
					for k, x := range c.Fields {
						if x == v {
							c.Fields[k] = engine.Value{Type: lang.Text, Text: name}
						}
					}
					es[j] = &c
				}
				better(es)
			}
		}
	}
	return steps
}

// worth is the value to maximise after the last event. There can be other
// "most" lines, whose values do not matter here.
func (q *question) worth(steps []Step) lang.Num { return last(steps).Decision.Values[q.name].Num }

// trace turns the answer of the solver into events.
func (w *world) trace(a *answer) []*engine.Event {
	// Monday, which is what time 0 means to the solver.
	start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	if !w.clock {
		start = start.Add(9 * time.Hour)
	}
	texts, taken := map[int64]string{}, map[string]bool{}
	text := func(id int64, field string) string {
		if id < int64(len(w.lits)) {
			return w.lits[id]
		}
		for k := 1; texts[id] == ""; k++ {
			name := fmt.Sprintf("%s-%d", field, k)
			if k > 50 {
				name = fmt.Sprintf("%c%d", 'a'+rune(k%26), k)
			}
			// To the solver this text is unlike all that the rules mention.
			like := slices.ContainsFunc(w.lits, func(l string) bool { return l != "" && strings.Contains(name, l) })
			if !taken[name] && (!like || k > 5000) {
				texts[id], taken[name] = name, true
			}
		}
		return texts[id]
	}
	var out []*engine.Event
	for i := range w.n {
		k := a.nums[fmt.Sprintf("k%d", i)]
		if k < 0 {
			continue
		}
		def := w.events[w.kinds[k]]
		e := &engine.Event{Type: def.Name, At: start.Add(time.Duration(a.nums[fmt.Sprintf("t%d", i)]) * time.Second), Fields: map[string]engine.Value{}}
		for _, f := range def.Fields {
			id := fmt.Sprintf("|%d.%s.%s|", i, def.Name, f.Name)
			v := engine.Value{Type: f.Type}
			_, known := w.used[id]
			switch {
			case !known && f.Optional, known && f.Optional && !a.bools[fmt.Sprintf("|%d.%s.%s?|", i, def.Name, f.Name)]:
				continue
			case !known: // no rule looks at it
				lo, hi := f.Range()
				v.Num, v.Text = min(max(0, lo), hi), "any"
			case f.Type == lang.Number:
				v.Num = lang.Num(a.nums[id])
			case f.Type == lang.Bool:
				v.Bool = a.bools[id]
			default:
				v.Text = text(a.nums[id], f.Name)
			}
			if f.Type != lang.Number {
				v.Num = 0
			}
			if f.Type != lang.Text {
				v.Text = ""
			}
			e.Fields[f.Name] = v
		}
		out = append(out, e)
	}
	return out
}

// job makes one result, or none.
type job func(ctx context.Context) []Result

// run does the jobs side by side.
func run(ctx context.Context, o Options, jobs []job) ([]Result, error) {
	if err := Available(o.Solver); err != nil {
		return nil, err
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		done int
		out  = make([][]Result, len(jobs))
		slot = make(chan struct{}, max(1, runtime.NumCPU()/2))
	)
	for i, j := range jobs {
		wg.Go(func() {
			slot <- struct{}{}
			defer func() { <-slot }()
			start := time.Now()
			rs := j(ctx)
			for k := range rs {
				rs[k].Took = time.Since(start).Round(time.Millisecond).String()
			}
			mu.Lock()
			defer mu.Unlock()
			out[i] = rs
			if done++; o.Progress != nil {
				o.Progress(done, len(jobs))
			}
		})
	}
	wg.Wait()
	all := slices.Concat(out...)
	if all == nil {
		all = []Result{}
	}
	order := []Level{Problem, Warning, Info, Skipped, OK}
	slices.SortStableFunc(all, func(a, b Result) int { return slices.Index(order, a.Level) - slices.Index(order, b.Level) })
	return all, ctx.Err()
}
