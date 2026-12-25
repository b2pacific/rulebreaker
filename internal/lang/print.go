package lang

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

var strength = map[string]int{"or": 1, "and": 2, "not": 3, "=": 4, "!=": 4, "<": 4, "<=": 4, ">": 4, ">=": 4, "in": 4, "+": 5, "-": 5, "*": 6, "/": 6, "neg": 7}

func quote(s string) string {
	s = strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func (e *Expr) String() string {
	if e == nil {
		return "?"
	}
	arg := func(i, least int) string {
		if i >= len(e.Args) {
			return "?"
		}
		s := e.Args[i].String()
		if k, ok := strength[e.Args[i].Op]; ok && k < least {
			return "(" + s + ")"
		}
		return s
	}
	all := func() string {
		var s []string
		for i := range e.Args {
			s = append(s, arg(i, 0))
		}
		return strings.Join(s, ", ")
	}
	k := strength[e.Op]
	switch e.Op {
	case "num":
		return e.Num.String()
	case "text":
		return quote(e.Text)
	case "bool":
		return fmt.Sprint(e.Bool)
	case "field", "list":
		return e.Text
	case "items":
		return "[" + all() + "]"
	case "got":
		return "got " + e.Text
	case "call":
		return e.Text + "(" + all() + ")"
	case "agg":
		return e.Agg.String()
	case "neg":
		return "-" + arg(0, k+1)
	case "not":
		if len(e.Args) == 1 && e.Args[0].Op == "in" {
			in := e.Args[0]
			return in.Args[0].String() + " not in " + in.Args[1].String()
		}
		return "not " + arg(0, k)
	case "and", "or":
		var s []string
		for i := range e.Args {
			s = append(s, arg(i, k+1))
		}
		return strings.Join(s, " "+e.Op+" ")
	case "+", "-", "*", "/":
		return arg(0, k) + " " + e.Op + " " + arg(1, k+1)
	}
	return arg(0, k+1) + " " + e.Op + " " + arg(1, k+1)
}

func (a *Agg) String() string {
	s := a.Fn + "(" + a.Stream
	if a.Field != "" {
		s += "." + a.Field
	}
	if len(a.By) > 0 {
		s += " by " + strings.Join(a.By, ", ")
	}
	if a.Where != nil {
		s += " where " + a.Where.String()
	}
	return s + ", " + a.Window.String() + ")"
}

func (w Window) String() string {
	for _, u := range []struct {
		n    Window
		name string
	}{{86400, "d"}, {3600, "h"}, {60, "m"}} {
		if w%u.n == 0 && w > 0 {
			return fmt.Sprintf("%d%s", w/u.n, u.name)
		}
	}
	return fmt.Sprintf("%ds", w)
}

func (f *Field) String() string {
	s := f.Name + " " + string(f.Type)
	if f.Min != nil && f.Max != nil {
		s += " " + f.Min.String() + ".." + f.Max.String()
	}
	if f.Whole {
		s += " whole"
	}
	if f.Optional {
		s += " optional"
	}
	return s
}

func note(s string) string {
	if s == "" {
		return ""
	}
	return " " + quote(s)
}

func (e *Event) String() string {
	s := "event " + e.Name + " {\n"
	for _, f := range e.Fields {
		s += "  " + f.String() + "\n"
	}
	return s + "}"
}

func (o *Outcome) String() string {
	s := "outcome " + o.Name
	if len(o.Fields) > 0 {
		var fs []string
		for _, f := range o.Fields {
			fs = append(fs, f.String())
		}
		s += "(" + strings.Join(fs, ", ") + ")"
	}
	if len(o.Excludes) > 0 {
		s += " excludes " + strings.Join(o.Excludes, ", ")
	}
	return s + note(o.Note)
}

func (l *List) String() string {
	return "list " + l.Name + " = " + (&Expr{Op: "items", Args: l.Items}).String()
}

// condition puts each part of a long condition on its own line.
func condition(e *Expr) string {
	if e != nil && e.Op == "and" {
		var s []string
		for _, a := range e.Args {
			p := a.String()
			if a.Op == "or" || a.Op == "and" {
				p = "(" + p + ")"
			}
			s = append(s, p)
		}
		return strings.Join(s, "\n   and ")
	}
	return e.String()
}

func (r *Rule) String() string {
	s := "rule " + r.Name + " on " + r.On + note(r.Note) + "\n  when " + condition(r.When) + "\n  then "
	if r.Then == nil {
		return s + "?"
	}
	return s + r.Then.String()
}

func (a *Action) String() string {
	if len(a.Args) == 0 {
		return a.Outcome
	}
	return (&Expr{Op: "call", Text: a.Outcome, Args: a.Args}).String()
}

func (p *Promise) String() string {
	word := map[string]string{"never": "when", "most": "of"}[p.Kind]
	return p.Kind + " " + p.Name + " on " + p.On + note(p.Note) + "\n  " + word + " " + condition(p.Expr)
}

func (c *Cell) String() string {
	switch {
	case c.Op == "any" || len(c.Args) == 0:
		return "any"
	case c.Op == "=":
		return c.Args[0].String()
	case c.Op == "between" && len(c.Args) == 2:
		return c.Args[0].String() + ".." + c.Args[1].String()
	}
	return c.Op + " " + c.Args[0].String()
}

func (t *Table) String() string {
	var in []string
	for _, e := range t.Inputs {
		in = append(in, e.String())
	}
	s := "table " + t.Name + " on " + t.On + note(t.Note) + "\n  when " + strings.Join(in, ", ") + "\n  then " + t.Outcome
	var grid [][]string
	var wide []int
	for _, r := range t.Rows {
		var line []string
		for _, c := range r.Cells {
			line = append(line, c.String())
		}
		if len(r.Args) > 0 {
			var a []string
			for _, e := range r.Args {
				a = append(a, e.String())
			}
			line = append(line, strings.Join(a, ", "))
		}
		for i, c := range line {
			if i == len(wide) {
				wide = append(wide, 0)
			}
			wide[i] = max(wide[i], utf8.RuneCountInString(c))
		}
		grid = append(grid, line)
	}
	for _, line := range grid {
		s += "\n  |"
		for i, c := range line {
			s += " " + c + strings.Repeat(" ", wide[i]-utf8.RuneCountInString(c)) + " |"
		}
	}
	return s
}

// Declaration is any part of a file.
type Declaration struct {
	Name string
	Span
	fmt.Stringer
}

// Declarations lists the parts of a file in the order of the text.
func (f *File) Declarations() (out []Declaration) {
	for _, d := range f.Events {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	for _, d := range f.Outcomes {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	for _, d := range f.Lists {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	for _, d := range f.Rules {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	for _, d := range f.Tables {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	for _, d := range f.Promises {
		out = append(out, Declaration{d.Name, d.Span, d})
	}
	slices.SortFunc(out, func(a, b Declaration) int { return a.Start - b.Start })
	return out
}

// Format prints each declaration in the usual form. What stands between them,
// such as comments, stays. A declaration with a comment inside is left alone.
func Format(src string, f *File) string {
	var b strings.Builder
	at := 0
	for _, d := range f.Declarations() {
		b.WriteString(src[at:d.Start])
		text := src[d.Start:d.End]
		if !commented(text) {
			text = d.String()
		}
		b.WriteString(text)
		at = d.End
	}
	b.WriteString(src[at:])
	return b.String()
}

func commented(s string) bool {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && quoted:
			i++
		case s[i] == '"':
			quoted = !quoted
		case s[i] == '#' && !quoted:
			return true
		}
	}
	return false
}
