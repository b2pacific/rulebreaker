package probe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
)

// A world is a sequence of n unknown events, written as solver variables. An
// event may be absent, but only at the beginning, so a world stands for every
// sequence of up to n events. Numbers are whole multiples of 0.0001, as in the
// engine, so that both round in the same way.
//
// In a proof there is one event, the last of a sequence of any length. What
// the aggregates say about the earlier ones is unknown, apart from a few facts
// that always hold. If even so there is no answer, there is none at all.
type world struct {
	n      int
	proof  bool
	kinds  []string // events that can happen
	events map[string]*lang.Event
	lits   []string // every text in the programs
	texts  int      // how many texts exist: lits and some others
	clock  bool     // hour or weekday are used

	out   strings.Builder
	names []string // to read back
	used  map[string]used
	done  map[string]bool
	pasts []*past
	hope  func(*past, string, string) // adds what may be assumed about the past
}

type used struct {
	i     int
	event string
	field *lang.Field
}

type unsupported struct{ why string }

func newWorld(n int, proof bool, programs ...*lang.Program) *world {
	w := &world{n: n, proof: proof, events: map[string]*lang.Event{}, used: map[string]used{}, done: map[string]bool{}}
	first := programs[0]
	seen := map[string]bool{}
	for _, p := range programs {
		eachExpr(p, func(e *lang.Expr) {
			if e.Op == "text" && !seen[e.Text] {
				seen[e.Text] = true
				w.lits = append(w.lits, e.Text)
			}
			w.clock = w.clock || e.Op == "call" && (e.Text == "hour" || e.Text == "weekday")
		})
	}
	w.texts = len(w.lits) + n + 1
	for _, e := range first.File.Events {
		if slices.ContainsFunc(programs, func(p *lang.Program) bool { return p.Events[e.Name] == nil || p.Events[e.Name].String() != e.String() }) {
			continue // two versions can be compared only on what both know
		}
		w.kinds = append(w.kinds, e.Name)
		w.events[e.Name] = e
		w.texts += len(e.Fields)
	}
	for i := range n {
		w.declare(fmt.Sprintf("t%d", i), "Int")
		k := fmt.Sprintf("k%d", i)
		w.declare(k, "Int")
		w.assert("(and (<= (- 1) %s) (< %s %d))", k, k, len(w.kinds))
		if i > 0 {
			w.assert("(<= t%d t%d)", i-1, i)
			w.assert("(=> (= k%d (- 1)) (and (= k%d (- 1)) (= t%d t%d)))", i, i-1, i-1, i)
		}
	}
	if w.clock {
		w.assert("(and (<= 0 t0) (< t0 604800))")
	} else {
		w.assert("(= t0 0)")
	}
	return w
}

// eachExpr visits every expression, also inside aggregates.
func eachExpr(p *lang.Program, f func(*lang.Expr)) {
	var visit func(e *lang.Expr)
	visit = func(e *lang.Expr) {
		e.Walk(func(e *lang.Expr) {
			f(e)
			if e.Agg != nil {
				visit(e.Agg.Where)
			}
		})
	}
	for _, l := range p.File.Lists {
		for _, it := range l.Items {
			visit(it)
		}
	}
	for _, r := range p.Rules {
		visit(r.When)
		for _, a := range r.Then.Args {
			visit(a)
		}
	}
	for _, pr := range p.File.Promises {
		visit(pr.Expr)
	}
}

func (w *world) declare(name, sort string) {
	fmt.Fprintf(&w.out, "(declare-const %s %s)\n", name, sort)
	w.names = append(w.names, name)
}

func (w *world) assert(format string, a ...any) {
	fmt.Fprintf(&w.out, "(assert "+format+")\n", a...)
}

// name gives a term a name, so that it is written out only once.
func (w *world) name(id, sort, term string) string {
	id = quoted(id)
	if !w.done[id] {
		w.done[id] = true
		fmt.Fprintf(&w.out, "(define-fun %s () %s %s)\n", id, sort, term)
	}
	return id
}

// quoted makes a symbol of any text.
func quoted(s string) string {
	return "|" + strings.NewReplacer("<", "<3c>", "|", "<7c>", `\`, "<5c>").Replace(s) + "|"
}

func integer(n int64) string {
	if n < 0 {
		return fmt.Sprintf("(- %d)", -n)
	}
	return fmt.Sprint(n)
}

func number(n lang.Num) term {
	return term{lang.Number, integer(int64(n)), "true", &n}
}

// term is a value. It exists only where def holds.
type term struct {
	t    lang.Type
	s    string
	def  string
	know *lang.Num // set for constants
}

func truth(s string) term { return term{t: lang.Bool, s: s, def: "true"} }

// holds reads a term as a condition: a missing value does not hold.
func (t term) holds() string { return and(t.def, t.s) }

func and(ts ...string) string {
	var keep []string
	for _, t := range ts {
		if t == "false" {
			return "false"
		}
		if t != "true" {
			keep = append(keep, t)
		}
	}
	return join("and", "true", keep)
}

func or(ts ...string) string {
	var keep []string
	for _, t := range ts {
		if t == "true" {
			return "true"
		}
		if t != "false" {
			keep = append(keep, t)
		}
	}
	return join("or", "false", keep)
}

func join(op, empty string, ts []string) string {
	switch len(ts) {
	case 0:
		return empty
	case 1:
		return ts[0]
	}
	return "(" + op + " " + strings.Join(ts, " ") + ")"
}

func not(t string) string {
	switch t {
	case "true":
		return "false"
	case "false":
		return "true"
	}
	return "(not " + t + ")"
}

func add(ts []string) string {
	if len(ts) == 0 {
		return "0"
	}
	return join("+", "0", ts)
}

// is says that event i is of a kind.
func (w *world) is(i int, event string) string {
	if w.events[event] == nil {
		return "false"
	}
	return fmt.Sprintf("(= k%d %d)", i, slices.Index(w.kinds, event))
}

// field returns the variable for a field and declares it on first use. Fields
// that nobody looks at do not reach the solver.
func (w *world) field(i int, event, name string) term {
	f := lang.FieldOf(w.events[event].Fields, name)
	id := fmt.Sprintf("|%d.%s.%s|", i, event, name)
	t := term{t: f.Type, s: id, def: "true"}
	if f.Optional {
		t.def = fmt.Sprintf("|%d.%s.%s?|", i, event, name)
	}
	if _, ok := w.used[id]; ok {
		return t
	}
	w.used[id] = used{i, event, f}
	if f.Optional {
		w.declare(t.def, "Bool")
	}
	switch f.Type {
	case lang.Bool:
		w.declare(id, "Bool")
	case lang.Text:
		w.declare(id, "Int")
		w.assert("(and (<= 0 %s) (< %s %d))", id, id, w.texts)
	case lang.Number:
		w.declare(id, "Int")
		lo, hi := f.Range()
		w.assert("(and (<= %s %s) (<= %s %s))", integer(int64(lo)), id, id, integer(int64(hi)))
		if f.Whole {
			w.assert("(= (mod %s %d) 0)", id, lang.One)
		}
	}
	return t
}

// rules writes the decisions of one program into a world.
type rules struct {
	*world
	p   *lang.Program
	tag string // tells two programs apart
}

func (r *rules) id(format string, a ...any) string { return r.tag + fmt.Sprintf(format, a...) }

// spot is where an expression is read: at event i, which is of a kind, before
// or after that event was decided.
type spot struct {
	i       int
	event   string
	decided bool
}

func (r *rules) expr(e *lang.Expr, at spot) term {
	arg := func(i int) term { return r.expr(e.Args[i], at) }
	switch e.Op {
	case "num":
		return number(e.Num)
	case "text":
		return term{t: lang.Text, s: fmt.Sprint(slices.Index(r.lits, e.Text)), def: "true"}
	case "bool":
		return truth(fmt.Sprint(e.Bool))
	case "field":
		return r.field(at.i, at.event, e.Text)
	case "got":
		if !at.decided {
			return truth("false")
		}
		return truth(r.given(e.Text, at.i))
	case "and", "or":
		var ts []string
		for i := range e.Args {
			ts = append(ts, arg(i).holds())
		}
		if e.Op == "and" {
			return truth(and(ts...))
		}
		return truth(or(ts...))
	case "not":
		return truth(not(arg(0).holds()))
	case "neg":
		a := arg(0)
		if a.know != nil {
			return number(-*a.know)
		}
		return term{t: lang.Number, s: "(- " + a.s + ")", def: a.def}
	case "+", "-", "*", "/":
		return arithmetic(e.Op, arg(0), arg(1))
	case "in":
		items := e.Args[1].Args
		if e.Args[1].Op == "list" {
			items = r.p.Lists[e.Args[1].Text].Items
		}
		a, any := arg(0), []string{}
		for _, it := range items {
			any = append(any, "(= "+a.s+" "+r.expr(it, at).s+")")
		}
		return truth(and(a.def, or(any...)))
	case "call":
		return r.call(e, at)
	case "agg":
		return r.agg(e.Agg, at)
	}
	a, b := arg(0), arg(1)
	op := e.Op
	if op == "!=" {
		return truth(and(a.def, b.def, not("(= "+a.s+" "+b.s+")")))
	}
	return truth(and(a.def, b.def, "("+op+" "+a.s+" "+b.s+")"))
}

func arithmetic(op string, a, b term) term {
	out := term{t: lang.Number, def: and(a.def, b.def)}
	if op == "*" && a.know != nil {
		a, b = b, a
	}
	if a.know != nil && b.know != nil {
		switch op {
		case "+":
			return number(a.know.Add(*b.know))
		case "-":
			return number(a.know.Add(-*b.know))
		case "*":
			return number(a.know.Mul(*b.know))
		}
	}
	switch op {
	case "+", "-":
		out.s = "(" + op + " " + a.s + " " + b.s + ")"
		return out
	}
	if b.know == nil {
		panic(unsupported{"it multiplies or divides two values that both vary"})
	}
	if op == "*" {
		out.s = fmt.Sprintf("(div (* %s %s) %d)", a.s, b.s, lang.One)
		return out
	}
	switch c := *b.know; {
	case c == 0:
		return term{t: lang.Number, s: "0", def: "false"}
	case c < 0:
		out.s = fmt.Sprintf("(div (* (- %d) %s) %d)", lang.One, a.s, -c)
	default:
		out.s = fmt.Sprintf("(div (* %d %s) %d)", lang.One, a.s, c)
	}
	return out
}

func (r *rules) call(e *lang.Expr, at spot) term {
	switch e.Text {
	case "hour":
		return term{t: lang.Number, s: fmt.Sprintf("(* %d (div (mod t%d 86400) 3600))", lang.One, at.i), def: "true"}
	case "weekday": // time 0 is a Monday
		return term{t: lang.Number, s: fmt.Sprintf("(* %d (+ 1 (div (mod t%d 604800) 86400)))", lang.One, at.i), def: "true"}
	case "has":
		return truth(r.expr(e.Args[0], at).def)
	}
	a, pattern := r.expr(e.Args[0], at), e.Args[1].Text
	var any []string
	for i, l := range r.lits {
		if matches(e.Text, l, pattern) {
			any = append(any, fmt.Sprintf("(= %s %d)", a.s, i))
		}
	}
	if r.proof { // other texts may match as well
		id := quoted(e.Text + " " + a.s + " " + pattern)
		if !r.done[id] {
			r.done[id] = true
			r.declare(id, "Bool")
		}
		any = append(any, fmt.Sprintf("(and (>= %s %d) %s)", a.s, len(r.lits), id))
	}
	return truth(and(a.def, or(any...)))
}

func matches(fn, text, pattern string) bool {
	if fn == "contains" {
		return strings.Contains(text, pattern)
	}
	return strings.HasPrefix(text, pattern)
}

// agg writes an aggregate as a sum over all earlier events.
func (r *rules) agg(a *lang.Agg, at spot) term {
	if r.proof {
		return r.unknown(a, at)
	}
	id := r.id("%s@%d %s %v", a, at.i, at.event, at.decided)
	var in, vals, defs []string
	for j := range at.i + 1 {
		m, v := r.member(a, at, j)
		if m == "false" {
			continue
		}
		in = append(in, r.name(fmt.Sprintf("%s:%d", id, j), "Bool", m))
		vals, defs = append(vals, v.s), append(defs, v.def)
	}
	out := term{t: lang.Number, def: "true"}
	each := func(value func(k int) string) string {
		var ts []string
		for k := range in {
			ts = append(ts, "(ite "+and(in[k], defs[k])+" "+value(k)+" 0)")
		}
		return add(ts)
	}
	one := fmt.Sprint(int64(lang.One))
	switch a.Fn {
	case "count":
		var ts []string
		for _, m := range in {
			ts = append(ts, "(ite "+m+" "+one+" 0)")
		}
		out.s = r.name(id, "Int", add(ts))
	case "sum":
		out.s = r.name(id, "Int", each(func(k int) string { return vals[k] }))
	case "distinct":
		var ts []string
		for k := range in {
			fresh := []string{in[k], defs[k]}
			for h := range k {
				fresh = append(fresh, not(and(in[h], defs[h], "(= "+vals[h]+" "+vals[k]+")")))
			}
			ts = append(ts, "(ite "+and(fresh...)+" "+one+" 0)")
		}
		out.s = r.name(id, "Int", add(ts))
	case "avg":
		have := r.name(id+" have", "Int", each(func(int) string { return "1" }))
		sum := r.name(id+" sum", "Int", each(func(k int) string { return vals[k] }))
		s := "0"
		for k := range in {
			s = fmt.Sprintf("(ite (= %s %d) (div %s %d) %s)", have, k+1, sum, k+1, s)
		}
		out.s, out.def = r.name(id, "Int", s), "(> "+have+" 0)"
	default: // min, max
		op, best, def := map[string]string{"min": "<", "max": ">"}[a.Fn], "0", "false"
		for k := range in {
			m := and(in[k], defs[k])
			best = r.name(fmt.Sprintf("%s best %d", id, k), "Int", "(ite "+and(m, or(not(def), "("+op+" "+vals[k]+" "+best+")"))+" "+vals[k]+" "+best+")")
			def = r.name(fmt.Sprintf("%s any %d", id, k), "Bool", or(def, m))
		}
		out.s, out.def = best, def
	}
	return out
}

// member says whether event j counts in an aggregate that is read at a spot,
// and with which value.
func (r *rules) member(a *lang.Agg, at spot, j int) (string, term) {
	decided := j < at.i || at.decided
	parts := []string{fmt.Sprintf("(< (- t%d t%d) %d)", at.i, j, a.Window)}
	v := number(0)
	sources := []string{a.Stream}
	if o := r.p.Outcomes[a.Stream]; o != nil {
		if !decided {
			return "false", v
		}
		parts = append(parts, r.given(o.Name, j))
		if a.Field != "" {
			v = r.valueOf(o, slices.IndexFunc(o.Fields, func(f *lang.Field) bool { return f.Name == a.Field }), j)
		}
		sources = nil
		for _, k := range r.kinds {
			if slices.ContainsFunc(r.p.Rules, func(x *lang.Rule) bool { return x.On == k && x.Then.Outcome == o.Name }) {
				sources = append(sources, k)
			}
		}
	} else {
		if r.events[a.Stream] == nil || j == at.i && at.event != a.Stream {
			return "false", v
		}
		if a.Where != nil {
			parts = append(parts, r.expr(a.Where, spot{j, a.Stream, decided}).holds())
		}
		if a.Field != "" {
			v = r.field(j, a.Stream, a.Field)
		}
	}
	var same []string
	for _, k := range sources {
		if j == at.i && k != at.event {
			continue
		}
		eq := []string{r.is(j, k)}
		for _, by := range a.By {
			x, y := r.field(at.i, at.event, by), r.field(j, k, by)
			if eq = append(eq, x.def, y.def); j != at.i {
				eq = append(eq, "(= "+x.s+" "+y.s+")")
			}
		}
		same = append(same, and(eq...))
	}
	return and(append(parts, or(same...))...), v
}

// fires says that a rule applies to event i.
func (r *rules) fires(x *lang.Rule, i int) string {
	id := r.id("fires %s@%d", x.Name, i)
	if r.done["|"+id+"|"] {
		return "|" + id + "|"
	}
	if r.events[x.On] == nil {
		return "false"
	}
	parts := []string{r.is(i, x.On), r.expr(x.When, spot{i, x.On, false}).holds()}
	if x.Table != "" {
		for _, y := range r.p.Rules {
			if y.Table == x.Table && y.Row < x.Row {
				parts = append(parts, not(r.fires(y, i)))
			}
		}
	}
	return r.name(id, "Bool", and(parts...))
}

// fits says that the values of a rule are allowed for its outcome.
func (r *rules) fits(x *lang.Rule, i int) string {
	var parts []string
	for k, a := range x.Then.Args {
		v, f := r.expr(a, spot{i, x.On, false}), r.p.Outcomes[x.Then.Outcome].Fields[k]
		parts = append(parts, v.def)
		if f.Type == lang.Number {
			lo, hi := f.Range()
			parts = append(parts, fmt.Sprintf("(<= %s %s %s)", integer(int64(lo)), v.s, integer(int64(hi))))
			if f.Whole {
				parts = append(parts, fmt.Sprintf("(= (mod %s %d) 0)", v.s, lang.One))
			}
		}
	}
	return and(parts...)
}

func (r *rules) giving(outcome string) (out []*lang.Rule) {
	for _, x := range r.p.Rules {
		if x.Then.Outcome == outcome {
			out = append(out, x)
		}
	}
	return out
}

// decided says that a rule gives the outcome to event i, before stronger
// outcomes are considered.
func (r *rules) decided(outcome string, i int) string {
	id := r.id("decided %s@%d", outcome, i)
	if r.done["|"+id+"|"] {
		return "|" + id + "|"
	}
	var any []string
	for _, x := range r.giving(outcome) {
		if r.events[x.On] != nil {
			any = append(any, and(r.fires(x, i), r.fits(x, i)))
		}
	}
	return r.name(id, "Bool", or(any...))
}

func (r *rules) given(outcome string, i int) string {
	id := r.id("given %s@%d", outcome, i)
	if r.done["|"+id+"|"] {
		return "|" + id + "|"
	}
	parts := []string{r.decided(outcome, i)}
	for _, o := range r.p.File.Outcomes {
		if o.Name == outcome {
			break
		}
		if engine.Excludes(r.p, o.Name, outcome) {
			parts = append(parts, not(r.given(o.Name, i)))
		}
	}
	return r.name(id, "Bool", and(parts...))
}

// valueOf is a value of an outcome: the first rule that gives it decides.
func (r *rules) valueOf(o *lang.Outcome, index, i int) term {
	id := r.id("value %s.%d@%d", o.Name, index, i)
	sort, s := "Int", "0"
	if o.Fields[index].Type == lang.Bool {
		sort, s = "Bool", "false"
	}
	if !r.done["|"+id+"|"] {
		all := r.giving(o.Name)
		for _, x := range slices.Backward(all) {
			if r.events[x.On] == nil {
				continue
			}
			s = "(ite " + and(r.fires(x, i), r.fits(x, i)) + " " + r.expr(x.Then.Args[index], spot{i, x.On, false}).s + " " + s + ")"
		}
		r.name(id, sort, s)
	}
	return term{t: o.Fields[index].Type, s: "|" + id + "|", def: "true"}
}
