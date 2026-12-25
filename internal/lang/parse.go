package lang

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Problem is a mistake in the source.
type Problem struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	Message string `json:"message"`
	pos     int
}

func (p Problem) Error() string { return fmt.Sprintf("%d:%d: %s", p.Line, p.Col, p.Message) }

// Problems is a list of mistakes. It is an error.
type Problems []Problem

func (ps Problems) Error() string {
	var s []string
	for _, p := range ps {
		s = append(s, p.Error())
	}
	return strings.Join(s, "\n")
}

type token struct {
	kind string // ident, num, dur, text, sym, end
	text string
	pos  int
	end  int
}

type parser struct {
	src  string
	toks []token
	i    int
	bad  Problems
	last int // depth of nesting
}

func problem(src string, pos int, format string, a ...any) Problem {
	pos = min(pos, len(src))
	before := src[:pos]
	return Problem{Line: strings.Count(before, "\n") + 1, Col: utf8.RuneCountInString(before[strings.LastIndex(before, "\n")+1:]) + 1, Message: fmt.Sprintf(format, a...), pos: pos}
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

func lex(src string) ([]token, error) {
	var out []token
	for i := 0; i < len(src); {
		c := src[i]
		start := i
		add := func(kind string, end int) {
			out = append(out, token{kind, src[start:end], start, end})
			i = end
		}
		r, size := utf8.DecodeRuneInString(src[i:])
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '"':
			var b strings.Builder
			j := i + 1
			for ; j < len(src) && src[j] != '"' && src[j] != '\n'; j++ {
				if src[j] == '\\' && j+1 < len(src) && (src[j+1] == '"' || src[j+1] == '\\') {
					j++
				}
				b.WriteByte(src[j])
			}
			if j >= len(src) || src[j] != '"' {
				return nil, problem(src, i, "this text has no closing quote")
			}
			out = append(out, token{"text", b.String(), i, j + 1})
			i = j + 1
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '.' && j+1 < len(src) && src[j+1] >= '0' && src[j+1] <= '9' && !strings.Contains(src[i:j], ".")) {
				j++
			}
			k := j
			for k < len(src) && isWord(rune(src[k])) {
				k++
			}
			switch src[j:k] {
			case "":
				add("num", j)
			case "s", "m", "h", "d":
				add("dur", k)
			default:
				return nil, problem(src, i, "%q is not a number or a time such as 10m", src[i:k])
			}
		case isWord(r):
			j := i + size
			for j < len(src) {
				r, n := utf8.DecodeRuneInString(src[j:])
				if !isWord(r) {
					break
				}
				j += n
			}
			add("ident", j)
		default:
			n := 1
			if i+1 < len(src) && slices.Contains([]string{"<=", ">=", "!=", ".."}, src[i:i+2]) {
				n = 2
			}
			if !strings.Contains("{}()[],.|=<>+-*/", src[i:i+1]) && n == 1 {
				return nil, problem(src, i, "unexpected %q", r)
			}
			add("sym", i+n)
		}
	}
	return append(out, token{"end", "the end", len(src), len(src)}), nil
}

var declarations = []string{"event", "outcome", "list", "rule", "table", "never", "most"}

var reserved = append([]string{"on", "when", "then", "of", "by", "where", "and", "or", "not", "in", "any", "got", "true", "false", "excludes", "optional", "whole"}, declarations...)

type stop struct{ p Problem }

func (p *parser) fail(t token, format string, a ...any) {
	panic(stop{problem(p.src, t.pos, format, a...)})
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != "end" {
		p.i++
	}
	return t
}

func (p *parser) is(text string) bool {
	t := p.peek()
	return (t.kind == "sym" || t.kind == "ident") && t.text == text
}

func (p *parser) take(text string) bool {
	if p.is(text) {
		p.i++
		return true
	}
	return false
}

func (p *parser) want(text, where string) {
	if !p.take(text) {
		p.fail(p.peek(), "expected %q %s, found %s", text, where, p.show())
	}
}

func (p *parser) show() string {
	if t := p.peek(); t.kind != "end" {
		return fmt.Sprintf("%q", t.text)
	}
	return "the end"
}

func (p *parser) name(what string) string {
	t := p.peek()
	if t.kind != "ident" || slices.Contains(reserved, t.text) {
		p.fail(t, "expected %s, found %s", what, p.show())
	}
	return p.next().text
}

func (p *parser) note() string {
	if p.peek().kind == "text" {
		return p.next().text
	}
	return ""
}

// Parse reads a source text. It reports as many mistakes as it can find, and
// returns the declarations that it could read even if there are some.
func Parse(src string) (*File, error) {
	f := &File{Events: []*Event{}, Outcomes: []*Outcome{}, Lists: []*List{}, Rules: []*Rule{}, Tables: []*Table{}, Promises: []*Promise{}}
	toks, err := lex(src)
	if err != nil {
		var p Problem
		errors.As(err, &p)
		return f, Problems{p}
	}
	p := &parser{src: src, toks: toks}
	for p.peek().kind != "end" {
		p.declaration(f)
	}
	if len(p.bad) > 0 {
		return f, p.bad
	}
	return f, nil
}

func (p *parser) declaration(f *File) {
	begin := p.i
	defer func() {
		switch r := recover().(type) {
		case nil:
		case stop:
			p.bad = append(p.bad, r.p)
			// Go on with the next declaration, which starts a line.
			for p.i = max(p.i, begin+1); p.peek().kind != "end"; p.i++ {
				t := p.peek()
				if t.kind == "ident" && slices.Contains(declarations, t.text) && strings.TrimSpace(p.src[strings.LastIndex(p.src[:t.pos], "\n")+1:t.pos]) == "" {
					break
				}
			}
		default:
			panic(r)
		}
	}()
	p.last = 0
	t := p.next()
	span := func() Span { return Span{t.pos, p.toks[p.i-1].end} }
	switch {
	case t.kind != "ident" || !slices.Contains(declarations, t.text):
		p.i--
		p.fail(t, "expected one of %s, found %s", strings.Join(declarations, ", "), p.show())
	case t.text == "event":
		e := &Event{Name: p.name("a name for the event")}
		p.want("{", "after the name")
		for !p.take("}") {
			e.Fields = append(e.Fields, p.field())
		}
		e.Span = span()
		f.Events = append(f.Events, e)
	case t.text == "outcome":
		o := &Outcome{Name: p.name("a name for the outcome")}
		if p.take("(") {
			for {
				o.Fields = append(o.Fields, p.field())
				if !p.take(",") {
					break
				}
			}
			p.want(")", "after the fields")
		}
		if p.take("excludes") {
			for {
				o.Excludes = append(o.Excludes, p.name("an outcome"))
				if !p.take(",") {
					break
				}
			}
		}
		o.Note = p.note()
		o.Span = span()
		f.Outcomes = append(f.Outcomes, o)
	case t.text == "list":
		l := &List{Name: p.name("a name for the list")}
		p.want("=", "after the name")
		l.Items = p.items()
		l.Span = span()
		f.Lists = append(f.Lists, l)
	case t.text == "rule":
		r := &Rule{Name: p.name("a name for the rule")}
		r.On = p.on()
		r.Note = p.note()
		p.want("when", "before the condition")
		r.When = p.expr()
		p.want("then", "after the condition")
		r.Then = &Action{pos: p.peek().pos, Outcome: p.name("an outcome")}
		if p.take("(") {
			r.Then.Args = p.args(")")
		}
		r.Span = span()
		f.Rules = append(f.Rules, r)
	case t.text == "table":
		tb := &Table{pos: t.pos, Name: p.name("a name for the table")}
		tb.On = p.on()
		tb.Note = p.note()
		p.want("when", "before the columns")
		for {
			tb.Inputs = append(tb.Inputs, p.expr())
			if !p.take(",") {
				break
			}
		}
		p.want("then", "after the columns")
		tb.Outcome = p.name("an outcome")
		for p.is("|") {
			tb.Rows = append(tb.Rows, p.row(len(tb.Inputs)))
		}
		tb.Span = span()
		f.Tables = append(f.Tables, tb)
	default: // never, most
		pr := &Promise{Kind: t.text, Name: p.name("a name")}
		pr.On = p.on()
		pr.Note = p.note()
		if t.text == "never" {
			p.want("when", "before the condition")
		} else {
			p.want("of", "before the value")
		}
		pr.Expr = p.expr()
		pr.Span = span()
		f.Promises = append(f.Promises, pr)
	}
}

func (p *parser) on() string {
	p.want("on", "and the event that it looks at")
	return p.name("an event")
}

func (p *parser) signed() Num {
	neg := p.take("-")
	t := p.peek()
	if t.kind != "num" {
		p.fail(t, "expected a number, found %s", p.show())
	}
	n, err := ParseNum(p.next().text)
	if err != nil {
		p.fail(t, "%v", err)
	}
	if neg {
		return -n
	}
	return n
}

func (p *parser) field() *Field {
	f := &Field{Name: p.name("a field")}
	t := p.peek()
	f.Type = Type(p.next().text)
	if t.kind != "ident" || f.Type != Number && f.Type != Text && f.Type != Bool {
		p.fail(t, "the type of %s must be number, text or bool", f.Name)
	}
	if k := p.peek(); f.Type == Number && (k.kind == "num" || p.is("-")) {
		lo := p.signed()
		p.want("..", "between the smallest and the largest value")
		hi := p.signed()
		if hi < lo {
			p.fail(k, "the range %s..%s is empty", lo, hi)
		}
		f.Min, f.Max = &lo, &hi
	}
	if k := p.peek(); p.take("whole") {
		if f.Whole = true; f.Type != Number {
			p.fail(k, "only numbers can be whole")
		}
	}
	f.Optional = p.take("optional")
	return f
}

func (p *parser) items() []*Expr {
	p.want("[", "to begin the list")
	return p.args("]")
}

func (p *parser) args(end string) []*Expr {
	var out []*Expr
	for !p.take(end) {
		if len(out) > 0 {
			p.want(",", "between the values")
		}
		out = append(out, p.expr())
	}
	return out
}

func (p *parser) row(inputs int) *Row {
	r := &Row{pos: p.peek().pos}
	p.want("|", "to begin the row")
	for range inputs {
		r.Cells = append(r.Cells, p.cell())
		p.want("|", "after the cell")
	}
	// The last cell holds the values of the outcome and may be left out.
	line := func(pos int) int { return strings.Count(p.src[:pos], "\n") }
	if t := p.peek(); t.kind != "end" && line(t.pos) == line(r.pos) {
		for !p.take("|") {
			if len(r.Args) > 0 {
				p.want(",", "between the values")
			}
			r.Args = append(r.Args, p.expr())
		}
	}
	return r
}

func (p *parser) cell() *Cell {
	t := p.peek()
	switch {
	case p.take("any"):
		return &Cell{Op: "any"}
	case p.take("in"):
		return &Cell{Op: "in", Args: []*Expr{p.set()}}
	case t.kind == "sym" && slices.Contains(comparisons, t.text):
		p.next()
		return &Cell{Op: t.text, Args: []*Expr{p.sum()}}
	}
	v := p.sum()
	if p.take("..") {
		return &Cell{Op: "between", Args: []*Expr{v, p.sum()}}
	}
	return &Cell{Op: "=", Args: []*Expr{v}}
}

var comparisons = []string{"=", "!=", "<", "<=", ">", ">="}

func (p *parser) expr() *Expr {
	if p.last++; p.last > 5000 {
		p.fail(p.peek(), "this is too long")
	}
	return p.chain("or", func() *Expr { return p.chain("and", p.not) })
}

// chain keeps a and b and c as one node with three arguments, which is what an
// editor shows as a list.
func (p *parser) chain(op string, next func() *Expr) *Expr {
	pos, args := p.peek().pos, []*Expr{next()}
	for p.take(op) {
		args = append(args, next())
	}
	if len(args) == 1 {
		return args[0]
	}
	return &Expr{Op: op, Args: args, pos: pos}
}

func (p *parser) not() *Expr {
	t := p.peek()
	if p.take("not") {
		if p.last++; p.last > 5000 {
			p.fail(t, "this is too long")
		}
		return &Expr{Op: "not", Args: []*Expr{p.not()}, pos: t.pos}
	}
	a := p.sum()
	t = p.peek()
	switch {
	case t.kind == "sym" && slices.Contains(comparisons, t.text):
		p.next()
		return &Expr{Op: t.text, Args: []*Expr{a, p.sum()}, pos: t.pos}
	case p.take("in"):
		return &Expr{Op: "in", Args: []*Expr{a, p.set()}, pos: t.pos}
	case p.is("not") && p.toks[p.i+1].text == "in":
		p.i += 2
		return &Expr{Op: "not", pos: t.pos, Args: []*Expr{{Op: "in", Args: []*Expr{a, p.set()}, pos: t.pos}}}
	}
	return a
}

func (p *parser) set() *Expr {
	t := p.peek()
	if p.is("[") {
		return &Expr{Op: "items", Args: p.items(), pos: t.pos}
	}
	return &Expr{Op: "list", Text: p.name("a list"), pos: t.pos}
}

func (p *parser) sum() *Expr  { return p.left(p.term, "+", "-") }
func (p *parser) term() *Expr { return p.left(p.value, "*", "/") }

func (p *parser) left(next func() *Expr, ops ...string) *Expr {
	a := next()
	for {
		t := p.peek()
		if t.kind != "sym" || !slices.Contains(ops, t.text) {
			return a
		}
		p.next()
		a = &Expr{Op: t.text, Args: []*Expr{a, next()}, pos: t.pos}
	}
}

var (
	aggregates = []string{"count", "sum", "avg", "min", "max", "distinct"}
	functions  = map[string]struct {
		args   []Type
		result Type
	}{
		"hour":        {nil, Number},
		"weekday":     {nil, Number},
		"contains":    {[]Type{Text, Text}, Bool},
		"starts_with": {[]Type{Text, Text}, Bool},
		"has":         {[]Type{""}, Bool},
	}
)

func (p *parser) value() *Expr {
	t := p.peek()
	if p.last++; p.last > 5000 {
		p.fail(t, "this is too long")
	}
	switch {
	case t.kind == "num":
		return &Expr{Op: "num", Num: p.signed(), pos: t.pos}
	case t.kind == "text":
		return &Expr{Op: "text", Text: p.next().text, pos: t.pos}
	case t.kind == "dur":
		p.fail(t, "a time such as %s belongs at the end of count(...) and the like", t.text)
	case p.take("true"), p.take("false"):
		return &Expr{Op: "bool", Bool: t.text == "true", pos: t.pos}
	case p.take("-"):
		if v := p.value(); v.Op == "num" {
			v.Num, v.pos = -v.Num, t.pos
			return v
		} else {
			return &Expr{Op: "neg", Args: []*Expr{v}, pos: t.pos}
		}
	case p.take("("):
		e := p.expr()
		p.want(")", "to close the bracket")
		return e
	case p.take("got"):
		return &Expr{Op: "got", Text: p.name("an outcome"), pos: t.pos}
	}
	name := p.name("a value")
	if !p.take("(") {
		return &Expr{Op: "field", Text: name, pos: t.pos}
	}
	if slices.Contains(aggregates, name) {
		return &Expr{Op: "agg", Agg: p.agg(name), pos: t.pos}
	}
	if _, ok := functions[name]; !ok {
		var known []string
		for f := range functions {
			known = append(known, f)
		}
		sort.Strings(known)
		p.fail(t, "there is no function %s; there are %s", name, strings.Join(append(slices.Clone(aggregates), known...), ", "))
	}
	return &Expr{Op: "call", Text: name, Args: p.args(")"), pos: t.pos}
}

func (p *parser) agg(fn string) *Agg {
	a := &Agg{Fn: fn, Stream: p.name("an event or an outcome")}
	if p.take(".") {
		a.Field = p.name("a field")
	}
	if p.take("by") {
		for {
			a.By = append(a.By, p.name("a field"))
			// A comma may also come before the time.
			if k := p.toks[min(p.i+1, len(p.toks)-1)]; !p.is(",") || k.kind != "ident" {
				break
			}
			p.next()
		}
	}
	if p.take("where") {
		a.Where = p.expr()
	}
	p.want(",", "and a time such as 10m")
	t := p.peek()
	if t.kind != "dur" {
		p.fail(t, "expected a time such as 30s, 10m, 1h or 7d, found %s", p.show())
	}
	p.next()
	n, err := ParseNum(t.text[:len(t.text)-1])
	unit := map[byte]Window{'s': 1, 'm': 60, 'h': 3600, 'd': 86400}[t.text[len(t.text)-1]]
	if err != nil || n <= 0 || n%One != 0 || n/One > Num(400*86400/unit) {
		p.fail(t, "%s must be a whole number and at most 400 days", t.text)
	}
	a.Window = Window(n/One) * unit
	p.want(")", "after the time")
	return a
}

// IsName reports whether a text can name an event, a field and so on.
func IsName(s string) bool {
	toks, err := lex(s)
	return err == nil && len(toks) == 2 && toks[0].kind == "ident" && toks[0].text == s && !slices.Contains(reserved, s)
}
