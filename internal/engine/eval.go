package engine

import (
	"slices"
	"strings"
	"time"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// scene is what an expression can see.
type scene struct {
	e       *Event
	now     int64
	got     []string // outcomes of e, inside the where of an aggregate
	decided bool     // e has its outcomes and is in the windows already
}

type eval func(s *scene) Value

func boolean(b bool) Value { return Value{Type: lang.Bool, Bool: b} }

func (x *Engine) compile(e *lang.Expr) eval {
	args := make([]eval, len(e.Args))
	for i, a := range e.Args {
		if e.Op != "in" || i == 0 {
			args[i] = x.compile(a)
		}
	}
	switch e.Op {
	case "num":
		v := Value{Type: lang.Number, Num: e.Num}
		return func(*scene) Value { return v }
	case "text":
		v := Value{Type: lang.Text, Text: e.Text}
		return func(*scene) Value { return v }
	case "bool":
		v := boolean(e.Bool)
		return func(*scene) Value { return v }
	case "field":
		name := e.Text
		return func(s *scene) Value { return s.e.Fields[name] }
	case "got":
		name := e.Text
		return func(s *scene) Value { return boolean(slices.Contains(s.got, name)) }
	case "and":
		return func(s *scene) Value {
			for _, a := range args {
				if !a(s).Bool {
					return boolean(false)
				}
			}
			return boolean(true)
		}
	case "or":
		return func(s *scene) Value {
			for _, a := range args {
				if a(s).Bool {
					return boolean(true)
				}
			}
			return boolean(false)
		}
	case "not":
		return func(s *scene) Value { return boolean(!args[0](s).Bool) }
	case "neg":
		return number(args, func(a, _ lang.Num) (lang.Num, bool) { return -a, true })
	case "+":
		return number(args, func(a, b lang.Num) (lang.Num, bool) { return a.Add(b), true })
	case "-":
		return number(args, func(a, b lang.Num) (lang.Num, bool) { return a.Add(-b), true })
	case "*":
		return number(args, func(a, b lang.Num) (lang.Num, bool) { return a.Mul(b), true })
	case "/":
		return number(args, func(a, b lang.Num) (lang.Num, bool) { return a.Div(b) })
	case "in":
		items := e.Args[1].Args
		if e.Args[1].Op == "list" {
			items = x.Program.Lists[e.Args[1].Text].Items
		}
		set := map[Value]bool{}
		for _, it := range items {
			if it.Op == "num" {
				set[Value{Type: lang.Number, Num: it.Num}] = true
			} else {
				set[Value{Type: lang.Text, Text: it.Text}] = true
			}
		}
		return func(s *scene) Value { return boolean(set[args[0](s)]) }
	case "call":
		return function(e.Text, args)
	case "agg":
		return x.aggregate(e.Agg)
	}
	op := e.Op
	return func(s *scene) Value {
		a, b := args[0](s), args[1](s)
		// A comparison with a missing value is false, whatever it asks.
		return boolean(a.Type != "" && b.Type != "" && compare(op, a, b))
	}
}

func compare(op string, a, b Value) bool {
	switch op {
	case "=":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a.Num < b.Num
	case "<=":
		return a.Num <= b.Num
	case ">":
		return a.Num > b.Num
	}
	return a.Num >= b.Num
}

func number(args []eval, f func(a, b lang.Num) (lang.Num, bool)) eval {
	return func(s *scene) Value {
		var v [2]lang.Num
		for i, a := range args {
			x := a(s)
			if x.Type == "" {
				return Value{}
			}
			v[i] = x.Num
		}
		if n, ok := f(v[0], v[1]); ok {
			return Value{Type: lang.Number, Num: n}
		}
		return Value{}
	}
}

func function(name string, args []eval) eval {
	clock := func(f func(time.Time) int) eval {
		return func(s *scene) Value {
			return Value{Type: lang.Number, Num: lang.Num(f(time.UnixMilli(s.now).UTC())) * lang.One}
		}
	}
	text := func(f func(a, b string) bool) eval {
		return func(s *scene) Value {
			a := args[0](s)
			return boolean(a.Type != "" && f(a.Text, args[1](s).Text))
		}
	}
	switch name {
	case "hour":
		return clock(time.Time.Hour)
	case "weekday": // Monday is 1 and Sunday is 7
		return clock(func(t time.Time) int { return (int(t.Weekday())+6)%7 + 1 })
	case "contains":
		return text(strings.Contains)
	case "starts_with":
		return text(strings.HasPrefix)
	}
	return func(s *scene) Value { return boolean(args[0](s).Type != "") } // has
}

// stream is the state of one aggregate. Expressions that read the same way
// share it.
type stream struct {
	*lang.Agg
	where  eval
	ofGot  bool // counts an outcome, not an event
	index  int  // of the field among the values of the outcome
	span   int64
	groups map[string]*window
}

func (x *Engine) aggregate(a *lang.Agg) eval {
	name := a.String()
	st := x.streams[name]
	if st == nil {
		st = &stream{Agg: a, span: a.Window.Duration().Milliseconds(), groups: map[string]*window{}}
		if a.Where != nil {
			st.where = x.compile(a.Where)
		}
		if o := x.Program.Outcomes[a.Stream]; o != nil {
			st.ofGot = true
			st.index = slices.IndexFunc(o.Fields, func(f *lang.Field) bool { return f.Name == a.Field })
		}
		x.streams[name] = st
		x.order = append(x.order, st)
	}
	return func(s *scene) Value {
		w := &window{}
		if key, ok := st.key(s.e); ok {
			if g := st.groups[key]; g != nil {
				w = g
				w.drop(st.Fn, s.now-st.span)
			}
			// The event itself counts too. While it is being decided, it is not
			// in the window yet and has no outcome.
			if !s.decided && !st.ofGot && st.takes(s) {
				return w.value(st.Fn, &item{s.now, s.e.Fields[st.Field]})
			}
		}
		return w.value(st.Fn, nil)
	}
}

func (st *stream) takes(s *scene) bool {
	return s.e.Type == st.Stream && (st.where == nil || st.where(s).Bool)
}

// key names the group of an event. An event without one of the fields belongs
// to no group.
func (st *stream) key(e *Event) (string, bool) {
	if len(st.By) == 1 && e.Fields[st.By[0]].Type == lang.Text {
		return e.Fields[st.By[0]].Text, true
	}
	var b strings.Builder
	for _, f := range st.By {
		v, ok := e.Fields[f]
		if !ok {
			return "", false
		}
		b.WriteString(v.String())
		b.WriteByte(',')
	}
	return b.String(), true
}
