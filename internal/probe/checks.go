package probe

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
)

func skipped(r Result, err error) []Result {
	r.Level, r.Message = Skipped, "Not checked: "+err.Error()+"."
	return []Result{r}
}

func upTo(n int) string {
	switch n {
	case 0:
		return "The search ran out of time, so nothing is known."
	case 1:
		return "Searched single events only, so this is not a proof."
	}
	return fmt.Sprintf("Searched every sequence of up to %d events, so this is not a proof.", n)
}

func last(steps []Step) Step {
	if len(steps) == 0 {
		return Step{}
	}
	return steps[len(steps)-1]
}

// Check looks for mistakes in a program.
func Check(ctx context.Context, p *lang.Program, o Options) ([]Result, error) {
	o = o.fill()
	jobs := promises(p, o)
	for _, r := range p.Rules {
		jobs = append(jobs, useful(p, r, o))
	}
	for i, a := range p.File.Outcomes {
		for _, b := range p.File.Outcomes[i+1:] {
			if engine.Excludes(p, a.Name, b.Name) {
				jobs = append(jobs, conflict(p, a.Name, b.Name, o))
			}
		}
	}
	for _, t := range p.File.Tables {
		jobs = append(jobs, gap(p, t, o))
	}
	return run(ctx, o, jobs)
}

// Promises checks only the promises.
func Promises(ctx context.Context, p *lang.Program, o Options) ([]Result, error) {
	o = o.fill()
	return run(ctx, o, promises(p, o))
}

func promises(p *lang.Program, o Options) (jobs []job) {
	for _, pr := range p.File.Promises {
		if pr.Kind == "never" {
			jobs = append(jobs, never(p, pr, o))
		} else {
			jobs = append(jobs, most(p, pr, o))
		}
	}
	return jobs
}

func never(p *lang.Program, pr *lang.Promise, o Options) job {
	return func(ctx context.Context) []Result {
		res := Result{Check: "promise", Name: pr.Name}
		at := func(i int) spot { return spot{i, pr.On, true} }
		q := &question{
			programs: []*lang.Program{p},
			goal:     func(rs []*rules, i int) string { return and(rs[0].is(i, pr.On), rs[0].expr(pr.Expr, at(i)).holds()) },
			shown:    func(s []Step) bool { return slices.Contains(last(s).Decision.Broken, pr.Name) },
		}
		if e := pr.Expr; (e.Op == ">" || e.Op == ">=") && e.Args[0].Op == "agg" && e.Args[1].Op == "num" {
			q.proof = func(rs []*rules) string {
				rs[0].induction(pr.On, e.Args[0].Agg, e.Op, e.Args[1].Num)
				return q.goal(rs, 0)
			}
		}
		ok, err := q.prove(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		if ok {
			res.Level, res.Proven, res.Message = OK, true, "This promise always holds, for any number of events."
			return []Result{res}
		}
		f, err := q.search(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		res.UpTo, res.Trace = f.upTo, f.steps
		if f.steps != nil {
			res.Level, res.Message = Problem, fmt.Sprintf("This promise can be broken with %s.", events(len(f.steps)))
		} else if res.Level, res.Message = OK, "No way to break this promise was found. "+upTo(f.upTo); f.upTo == 0 {
			res.Level = Skipped
		}
		return []Result{res}
	}
}

func events(n int) string {
	if n == 1 {
		return "one event"
	}
	return fmt.Sprintf("%d events", n)
}

func most(p *lang.Program, pr *lang.Promise, o Options) job {
	return func(ctx context.Context) []Result {
		res := Result{Check: "most", Name: pr.Name}
		value := func(rs []*rules, i int) term { return rs[0].expr(pr.Expr, spot{i, pr.On, true}) }
		q := &question{
			programs: []*lang.Program{p},
			name:     pr.Name,
			goal:     func(rs []*rules, i int) string { return and(rs[0].is(i, pr.On), value(rs, i).def) },
			most:     func(rs []*rules, i int) string { return value(rs, i).s },
			shown:    func(s []Step) bool { return last(s).Decision.Values[pr.Name].Type != "" },
		}
		var values []string
		grew := false
		for _, n := range q.sizes(min(o.Events, 10)) {
			steps, status, err := q.try(ctx, o, n, o.Budget/4)
			if err != nil {
				return skipped(res, err)
			}
			if status == "unknown" {
				break
			}
			res.UpTo = n
			if status != "sat" {
				continue
			}
			v := last(steps).Decision.Values[pr.Name].Num
			if grew = res.Most == nil || v > *res.Most; !grew {
				continue
			}
			res.Most, res.Trace = &v, steps
			values = append(values, fmt.Sprintf("%s with %s", v, events(len(steps))))
			// If nothing can go beyond this value, we are done.
			above := &question{programs: q.programs, goal: func(rs []*rules, i int) string {
				if pr.Expr.Op == "agg" {
					rs[0].induction(pr.On, pr.Expr.Agg, ">", v)
				}
				t := value(rs, i)
				return and(q.goal(rs, i), fmt.Sprintf("(> %s %s)", t.s, integer(int64(v))))
			}}
			if ok, err := above.prove(ctx, o); err == nil && ok {
				res.Level, res.Proven, res.Message = Info, true, fmt.Sprintf("The most is %s. Nothing can go beyond it.", v)
				return []Result{res}
			}
		}
		switch {
		case res.Most == nil:
			res.Level, res.Message = Skipped, "No value was found. "+upTo(res.UpTo)
		case grew && len(values) > 1:
			res.Level, res.Message = Warning, "It keeps growing with the number of events: "+strings.Join(values, ", ")+"."
		default:
			res.Level, res.Message = Info, fmt.Sprintf("The most found is %s. %s", res.Most, upTo(res.UpTo))
		}
		return []Result{res}
	}
}

// useful finds rules that never apply, or that never change a decision.
func useful(p *lang.Program, r *lang.Rule, o Options) job {
	return func(ctx context.Context) []Result {
		res := Result{Check: "rule", Name: r.Name}
		fires := &question{
			programs: []*lang.Program{p},
			goal:     func(rs []*rules, i int) string { return rs[0].fires(r, i) },
			shown:    func(s []Step) bool { return slices.Contains(last(s).Decision.Matched, r.Name) },
		}
		counts := *fires
		counts.goal = func(rs []*rules, i int) string {
			parts := []string{rs[0].fires(r, i), rs[0].fits(r, i), rs[0].given(r.Then.Outcome, i)}
			for _, x := range rs[0].giving(r.Then.Outcome) {
				if x == r && len(r.Then.Args) > 0 {
					break // with values, the first rule decides
				}
				if x != r {
					parts = append(parts, not(and(rs[0].fires(x, i), rs[0].fits(x, i))))
				}
			}
			return and(parts...)
		}
		dead, err := fires.prove(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		if dead {
			res.Level, res.Proven, res.Message = Warning, true, "This rule can never apply."
			return []Result{res}
		}
		if idle, err := counts.prove(ctx, o); err == nil && idle {
			res.Level, res.Proven, res.Message = Warning, true, "This rule never changes a decision: whenever it applies, other rules decide."
			return []Result{res}
		}
		f, err := counts.search(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		if res.UpTo = f.upTo; f.steps != nil {
			res.Level, res.Message, res.Trace = OK, fmt.Sprintf("This rule can decide, for example after %s.", events(len(f.steps))), f.steps
			return []Result{res}
		}
		res.Level, res.Message = Warning, "No case was found in which this rule decides. "+upTo(f.upTo)
		if f.upTo == 0 {
			res.Level = Skipped
		}
		return []Result{res}
	}
}

// conflict finds an event for which rules want outcomes that exclude each
// other. The stronger one wins, which may or may not be what the author meant.
func conflict(p *lang.Program, strong, weak string, o Options) job {
	return func(ctx context.Context) []Result {
		res := Result{Check: "conflict", Name: strong + " and " + weak}
		q := &question{
			programs: []*lang.Program{p},
			goal: func(rs []*rules, i int) string {
				return and(rs[0].given(strong, i), rs[0].decided(weak, i))
			},
			shown: func(s []Step) bool {
				d := last(s).Decision
				return d.Has(strong) && slices.Contains(d.Dropped, weak)
			},
		}
		if ok, err := q.prove(ctx, o); err != nil {
			return skipped(res, err)
		} else if ok {
			res.Level, res.Proven, res.Message = OK, true, "No event can get both."
			return []Result{res}
		}
		f, err := q.search(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		if res.UpTo = f.upTo; f.steps == nil {
			res.Level, res.Message = OK, "No event was found that gets both. "+upTo(f.upTo)
			return []Result{res}
		}
		res.Level, res.Trace = Info, f.steps
		res.Message = fmt.Sprintf("Rules can disagree: one wants %s and another %s. Then %s wins.", strong, weak, strong)
		return []Result{res}
	}
}

// gap finds an event that no row of a table covers.
func gap(p *lang.Program, t *lang.Table, o Options) job {
	return func(ctx context.Context) []Result {
		res := Result{Check: "gap", Name: t.Name}
		var rows []*lang.Rule
		for _, r := range p.Rules {
			if r.Table == t.Name {
				rows = append(rows, r)
			}
		}
		q := &question{
			programs: []*lang.Program{p},
			goal: func(rs []*rules, i int) string {
				parts := []string{rs[0].is(i, t.On)}
				for _, in := range t.Inputs {
					parts = append(parts, rs[0].expr(in, spot{i, t.On, false}).def)
				}
				for _, r := range rows {
					parts = append(parts, not(rs[0].fires(r, i)))
				}
				return and(parts...)
			},
			shown: func(s []Step) bool {
				l := last(s)
				return l.Event != nil && l.Event.Type == t.On && !slices.ContainsFunc(rows, func(r *lang.Rule) bool { return slices.Contains(l.Decision.Matched, r.Name) })
			},
		}
		if ok, err := q.prove(ctx, o); err != nil {
			return skipped(res, err)
		} else if ok {
			res.Level, res.Proven, res.Message = OK, true, "The rows cover every case."
			return []Result{res}
		}
		f, err := q.search(ctx, o)
		if err != nil {
			return skipped(res, err)
		}
		if res.UpTo = f.upTo; f.steps == nil {
			res.Level, res.Message = OK, "No case was found that the rows leave out. "+upTo(f.upTo)
			return []Result{res}
		}
		res.Level, res.Trace, res.Message = Info, f.steps, "Some cases match no row, so the table decides nothing for them."
		return []Result{res}
	}
}

// Compare finds events that two versions decide differently.
func Compare(ctx context.Context, before, after *lang.Program, o Options) ([]Result, error) {
	o = o.fill()
	var jobs []job
	// Only events that both versions describe in the same way are compared.
	var left []Result
	shared := false
	leave := func(event, why string) {
		left = append(left, Result{Check: "change", Name: event, Level: Warning, Message: "Not compared: the event " + event + " " + why + "."})
	}
	for _, e := range after.File.Events {
		if old := before.Events[e.Name]; old == nil {
			leave(e.Name, "is new")
		} else if old.String() != e.String() {
			leave(e.Name, "is described differently in the two versions")
		} else {
			shared = true
		}
	}
	for _, e := range before.File.Events {
		if after.Events[e.Name] == nil {
			leave(e.Name, "is gone")
		}
	}
	var names []string // of outcomes, those of the new version first
	for _, x := range slices.Concat(after.File.Outcomes, before.File.Outcomes) {
		if !slices.Contains(names, x.Name) {
			names = append(names, x.Name)
		}
	}
	programs := []*lang.Program{before, after}
	if len(left) == 0 {
		equal := &question{programs: programs, goal: func(rs []*rules, i int) string {
			var parts []string
			for _, name := range names {
				a, b := rs[0].maybe(name, i), rs[1].maybe(name, i)
				parts = append(parts, not("(= "+a+" "+b+")"), and(a, b, differ(rs, name, i)))
			}
			return or(parts...)
		}}
		if err := Available(o.Solver); err != nil {
			return nil, err
		}
		// If one step cannot make a difference while there was none before,
		// there never is one.
		if ok, err := equal.prove(ctx, o); err == nil && ok {
			return []Result{{Check: "change", Name: "all outcomes", Level: OK, Proven: true, Message: "Both versions decide the same, for any number of events."}}, nil
		}
	}
	for _, name := range names {
		had := func(s Step) (*engine.Given, *engine.Given) {
			find := func(d *engine.Decision) *engine.Given {
				if d != nil {
					for i := range d.Given {
						if d.Given[i].Outcome == name {
							return &d.Given[i]
						}
					}
				}
				return nil
			}
			return find(s.Before), find(&s.Decision)
		}
		add := func(what string, goal func([]*rules, int) string, shown func(a, b *engine.Given) bool) {
			q := &question{programs: programs, goal: goal, shown: func(s []Step) bool { return len(s) > 0 && shown(had(last(s))) }}
			jobs = append(jobs, func(ctx context.Context) []Result {
				res := Result{Check: "change", Name: name}
				f, err := q.search(ctx, o)
				if err != nil {
					return skipped(res, err)
				}
				if res.UpTo = f.upTo; f.steps == nil {
					return nil
				}
				res.Level, res.Trace, res.Message = Info, f.steps, fmt.Sprintf(what, name)
				return []Result{res}
			})
		}
		add("Some events get %s only with the old version.",
			func(rs []*rules, i int) string { return and(rs[0].maybe(name, i), not(rs[1].maybe(name, i))) },
			func(a, b *engine.Given) bool { return a != nil && b == nil })
		add("Some events get %s only with the new version.",
			func(rs []*rules, i int) string { return and(rs[1].maybe(name, i), not(rs[0].maybe(name, i))) },
			func(a, b *engine.Given) bool { return a == nil && b != nil })
		if o := after.Outcomes[name]; o != nil && len(o.Fields) > 0 && before.Outcomes[name] != nil {
			add("Some events get %s with other values than before.",
				func(rs []*rules, i int) string {
					return and(rs[0].maybe(name, i), rs[1].maybe(name, i), differ(rs, name, i))
				},
				func(a, b *engine.Given) bool { return a != nil && b != nil && !slices.Equal(a.Values, b.Values) })
		}
	}
	out, err := run(ctx, o, jobs)
	if err == nil && len(out) == 0 && (shared || len(left) == 0) {
		what := "No event"
		if len(left) > 0 {
			what = "No other event"
		}
		out = []Result{{Check: "change", Name: "all outcomes", Level: OK, UpTo: o.Events, Message: what + " was found that the versions decide differently. The search was limited, so this is not a proof."}}
	}
	return append(left, out...), err
}

// maybe is given, for an outcome that this version may not have.
func (r *rules) maybe(outcome string, i int) string {
	if r.p.Outcomes[outcome] == nil {
		return "false"
	}
	return r.given(outcome, i)
}

// differ says that two versions give an outcome with different values.
func differ(rs []*rules, name string, i int) string {
	a, b := rs[0].p.Outcomes[name], rs[1].p.Outcomes[name]
	if a == nil || b == nil {
		return "false"
	}
	if len(a.Fields) != len(b.Fields) {
		return "true"
	}
	var parts []string
	for k := range a.Fields {
		if a.Fields[k].Type != b.Fields[k].Type {
			return "true"
		}
		parts = append(parts, not("(= "+rs[0].valueOf(a, k, i).s+" "+rs[1].valueOf(b, k, i).s+")"))
	}
	return or(parts...)
}
