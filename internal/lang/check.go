package lang

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Program is a checked file. Tables are turned into rules.
type Program struct {
	File     *File
	Source   string
	Events   map[string]*Event
	Outcomes map[string]*Outcome
	Lists    map[string]*List
	Rules    []*Rule // in the order of the source, rows of tables included
}

// FieldOf returns a field of an event or an outcome, or nil.
func FieldOf(fields []*Field, name string) *Field {
	for _, f := range fields {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// Load parses and checks a source text.
func Load(src string) (*Program, error) {
	f, err := Parse(src)
	p := &Program{File: f, Source: src, Events: map[string]*Event{}, Outcomes: map[string]*Outcome{}, Lists: map[string]*List{}}
	var bad Problems
	if err != nil && !errors.As(err, &bad) {
		return p, err
	}
	c := &checker{p: p, parsed: len(bad) == 0, bad: bad}
	c.all()
	if len(c.bad) > 0 {
		slices.SortStableFunc(c.bad, func(a, b Problem) int { return cmp.Or(a.Line-b.Line, a.Col-b.Col) })
		return p, c.bad
	}
	return p, nil
}

type checker struct {
	p      *Program
	parsed bool
	bad    Problems

	ev    *Event // what bare field names refer to
	where bool   // inside the condition of an aggregate
}

func (c *checker) fail(pos int, format string, a ...any) {
	c.bad = append(c.bad, problem(c.p.Source, pos, format, a...))
}

func (c *checker) fields(owner string, pos int, fs []*Field) {
	seen := map[string]bool{}
	for _, f := range fs {
		if seen[f.Name] {
			c.fail(pos, "%s has two fields called %s", owner, f.Name)
		}
		seen[f.Name] = true
	}
}

func (c *checker) all() {
	f, names := c.p.File, map[string]bool{}
	declare := func(name string, s Span) bool {
		if names[name] {
			c.fail(s.Start, "the name %s is used twice", name)
			return false
		}
		names[name] = true
		return true
	}
	for _, e := range f.Events {
		if declare(e.Name, e.Span) {
			c.p.Events[e.Name] = e
		}
		c.fields(e.Name, e.Span.Start, e.Fields)
	}
	for _, o := range f.Outcomes {
		if declare(o.Name, o.Span) {
			c.p.Outcomes[o.Name] = o
		}
		c.fields(o.Name, o.Span.Start, o.Fields)
		for _, x := range o.Fields {
			if x.Optional {
				c.fail(o.Span.Start, "the values of an outcome cannot be optional")
			}
		}
	}
	for _, o := range f.Outcomes {
		for _, x := range o.Excludes {
			if c.p.Outcomes[x] == nil || x == o.Name {
				c.fail(o.Span.Start, "%s excludes %s, which is not another outcome", o.Name, x)
			}
		}
	}
	for _, l := range f.Lists {
		if declare(l.Name, l.Span) {
			c.p.Lists[l.Name] = l
		}
		c.items(l.Items, l.Span.Start)
	}
	if !c.parsed && len(f.Events) == 0 {
		return // everything else would only repeat the first mistake
	}
	for _, r := range f.Rules {
		declare(r.Name, r.Span)
		c.rule(r, r.Span.Start)
		c.p.Rules = append(c.p.Rules, r)
	}
	for _, t := range f.Tables {
		declare(t.Name, t.Span)
		if len(t.Rows) == 0 {
			c.fail(t.pos, "the table %s has no rows", t.Name)
		}
		for i, row := range t.Rows {
			r := &Rule{Name: fmt.Sprintf("%s#%d", t.Name, i+1), On: t.On, Note: t.Note, When: row.condition(t.Inputs), Span: t.Span,
				Then: &Action{Outcome: t.Outcome, Args: row.Args, pos: row.pos}, Table: t.Name, Row: i + 1}
			before := len(c.bad)
			c.rule(r, t.Span.Start)
			c.p.Rules = append(c.p.Rules, r)
			if len(c.bad) > before {
				break // the other rows would repeat it
			}
		}
	}
	// Sort by place in the source, so that tables and rules can be mixed.
	slices.SortStableFunc(c.p.Rules, func(a, b *Rule) int { return a.Span.Start - b.Span.Start })
	for _, pr := range f.Promises {
		declare(pr.Name, pr.Span)
		if c.event(pr.On, pr.Span.Start); c.ev == nil {
			continue
		}
		if pr.Kind == "never" {
			c.want(pr.Expr, Bool)
		} else {
			c.want(pr.Expr, Number)
		}
	}
}

// condition writes a row of a table as an expression.
func (r *Row) condition(inputs []*Expr) *Expr {
	out := &Expr{Op: "and", pos: r.pos}
	for i, c := range r.Cells {
		if i >= len(inputs) || c.Op == "any" {
			continue
		}
		one := func(op string, arg *Expr) *Expr {
			in := *inputs[i] // a copy, so that a mistake is reported at the row
			in.pos = r.pos
			return &Expr{Op: op, Args: []*Expr{&in, arg}, pos: r.pos}
		}
		if c.Op == "between" {
			out.Args = append(out.Args, one(">=", c.Args[0]), one("<=", c.Args[1]))
		} else {
			out.Args = append(out.Args, one(c.Op, c.Args[0]))
		}
	}
	switch len(out.Args) {
	case 0:
		return &Expr{Op: "bool", Bool: true, pos: r.pos}
	case 1:
		return out.Args[0]
	}
	return out
}

func (c *checker) event(name string, pos int) {
	if c.ev = c.p.Events[name]; c.ev == nil {
		c.fail(pos, "there is no event %s", name)
	}
}

func (c *checker) rule(r *Rule, pos int) {
	if c.event(r.On, pos); c.ev == nil {
		return
	}
	c.want(r.When, Bool)
	o := c.p.Outcomes[r.Then.Outcome]
	if o == nil {
		c.fail(r.Then.pos, "there is no outcome %s", r.Then.Outcome)
		return
	}
	if len(o.Fields) != len(r.Then.Args) {
		c.fail(r.Then.pos, "%s takes %d values, not %d", o.Name, len(o.Fields), len(r.Then.Args))
		return
	}
	for i, a := range r.Then.Args {
		c.want(a, o.Fields[i].Type)
	}
}

func (c *checker) items(items []*Expr, pos int) Type {
	var t Type
	for _, x := range items {
		if x.Op != "num" && x.Op != "text" {
			c.fail(max(pos, x.pos), "a list can hold only numbers or texts")
			return ""
		}
		x.Type = map[string]Type{"num": Number, "text": Text}[x.Op]
		if t != "" && x.Type != t {
			c.fail(max(pos, x.pos), "a list cannot mix numbers and texts")
			return ""
		}
		t = x.Type
	}
	if t == "" {
		c.fail(pos, "a list cannot be empty")
	}
	return t
}

func (c *checker) want(e *Expr, t Type) {
	if got := c.expr(e); got != "" && t != "" && got != t {
		c.fail(e.pos, "%s is a %s, but a %s is needed", e, got, t)
	}
}

// expr returns the type of e, or nothing after a mistake that was reported.
func (c *checker) expr(e *Expr) Type {
	e.Type = c.typeOf(e)
	return e.Type
}

func (c *checker) typeOf(e *Expr) Type {
	switch e.Op {
	case "num":
		return Number
	case "text":
		return Text
	case "bool":
		return Bool
	case "field":
		f := FieldOf(c.ev.Fields, e.Text)
		if f == nil {
			c.fail(e.pos, "%s has no field %s%s", c.ev.Name, e.Text, hint(e.Text, c.ev.Fields))
			return ""
		}
		return f.Type
	case "got":
		if !c.where {
			c.fail(e.pos, "\"got\" belongs in the where of an aggregate, such as count(%s where got %s, 1h)", c.ev.Name, e.Text)
		} else if c.p.Outcomes[e.Text] == nil {
			c.fail(e.pos, "there is no outcome %s", e.Text)
		}
		return Bool
	case "and", "or", "not":
		for _, a := range e.Args {
			c.want(a, Bool)
		}
		return Bool
	case "neg", "+", "-", "*", "/":
		for _, a := range e.Args {
			c.want(a, Number)
		}
		return Number
	case "<", "<=", ">", ">=":
		c.want(e.Args[0], Number)
		c.want(e.Args[1], Number)
		return Bool
	case "=", "!=":
		if a, b := c.expr(e.Args[0]), c.expr(e.Args[1]); a != "" && b != "" && a != b {
			c.fail(e.pos, "%s is a %s and %s is a %s, so they are never equal", e.Args[0], a, e.Args[1], b)
		}
		return Bool
	case "in":
		a, set, t := c.expr(e.Args[0]), e.Args[1], Type("")
		if set.Op == "list" {
			l := c.p.Lists[set.Text]
			if l == nil {
				c.fail(set.pos, "there is no list %s", set.Text)
				return Bool
			}
			if len(l.Items) > 0 {
				t = l.Items[0].Type
			}
		} else {
			t = c.items(set.Args, set.pos)
		}
		if a != "" && t != "" && a != t {
			c.fail(e.pos, "%s is a %s, but the list holds a %s", e.Args[0], a, t)
		}
		return Bool
	case "call":
		f := functions[e.Text]
		if len(e.Args) != len(f.args) {
			c.fail(e.pos, "%s takes %d values, not %d", e.Text, len(f.args), len(e.Args))
			return f.result
		}
		if (e.Text == "hour" || e.Text == "weekday") && c.where {
			c.fail(e.pos, "%s() cannot be used inside an aggregate", e.Text)
		}
		for i, a := range e.Args {
			c.want(a, f.args[i])
			if e.Text == "has" && a.Op != "field" {
				c.fail(a.pos, "has(...) needs a field")
			}
			if i == 1 && a.Op != "text" {
				c.fail(a.pos, "the second value of %s must be a text in quotes", e.Text)
			}
		}
		return f.result
	case "agg":
		return c.agg(e)
	}
	c.fail(e.pos, "%q cannot be used here", e.Op)
	return ""
}

func (c *checker) agg(e *Expr) Type {
	a := e.Agg
	if c.where {
		c.fail(e.pos, "an aggregate cannot stand inside another one")
		return Number
	}
	var sources []*Event // whose fields "by" and "where" can use
	fields := []*Field(nil)
	if ev := c.p.Events[a.Stream]; ev != nil {
		sources, fields = []*Event{ev}, ev.Fields
	} else if o := c.p.Outcomes[a.Stream]; o != nil {
		fields = o.Fields
		seen := map[string]bool{}
		add := func(on, outcome string) {
			if ev := c.p.Events[on]; ev != nil && outcome == a.Stream && !seen[on] {
				seen[on] = true
				sources = append(sources, ev)
			}
		}
		for _, r := range c.p.File.Rules {
			add(r.On, r.Then.Outcome)
		}
		for _, t := range c.p.File.Tables {
			add(t.On, t.Outcome)
		}
		if a.Where != nil {
			c.fail(a.Where.pos, "\"where\" works on events, and %s is an outcome", a.Stream)
			return Number
		}
	} else {
		c.fail(e.pos, "there is no event or outcome %s", a.Stream)
		return Number
	}
	for _, by := range a.By {
		mine := FieldOf(c.ev.Fields, by)
		if mine == nil {
			c.fail(e.pos, "\"by %s\" needs a field %s in %s, the event being decided", by, by, c.ev.Name)
			continue
		}
		for _, s := range sources {
			if f := FieldOf(s.Fields, by); f == nil || f.Type != mine.Type {
				c.fail(e.pos, "\"by %s\" needs a %s field %s in %s", by, mine.Type, by, s.Name)
			}
		}
	}
	if a.Fn == "count" {
		if a.Field != "" {
			c.fail(e.pos, "count counts events and takes no field; use distinct(%s.%s, ...) to count different values", a.Stream, a.Field)
		}
	} else if f := FieldOf(fields, a.Field); a.Field == "" {
		c.fail(e.pos, "%s needs a field, such as %s(%s.amount, 1h)", a.Fn, a.Fn, a.Stream)
	} else if f == nil {
		c.fail(e.pos, "%s has no field %s%s", a.Stream, a.Field, hint(a.Field, fields))
	} else if f.Type != Number && a.Fn != "distinct" {
		c.fail(e.pos, "%s needs a number, but %s.%s is a %s", a.Fn, a.Stream, a.Field, f.Type)
	}
	if a.Where != nil {
		outer := c.ev
		c.ev, c.where = sources[0], true
		c.want(a.Where, Bool)
		c.ev, c.where = outer, false
	}
	return Number
}

// hint names a field that differs only in case or by one letter.
func hint(name string, fields []*Field) string {
	for _, f := range fields {
		if strings.EqualFold(f.Name, name) || near(f.Name, name) {
			return fmt.Sprintf("; did you mean %s?", f.Name)
		}
	}
	return ""
}

func near(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	if len(b)-len(a) > 1 || len(b) < 3 {
		return false
	}
	i := 0
	for i < len(a) && a[i] == b[i] {
		i++
	}
	if len(a) == len(b) {
		return i == len(a) || a[i+1:] == b[i+1:]
	}
	return a[i:] == b[i+1:]
}
