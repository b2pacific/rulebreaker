package probe

import (
	"fmt"
	"slices"
	"strings"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// past is a set of earlier events in a proof: those that an aggregate would
// look at. There can be any number of them, so only facts that hold for every
// such set are written down.
type past struct {
	key    string
	event  string // the event that asks
	stream string
	only   string // the one event that gives the outcome, if the stream is an outcome
	by     []string
	where  []string // conditions, all of which hold
	window lang.Window
	n      string // how many
	fields map[string]*pastField
}

type pastField struct {
	lo, hi int64
	have   string // how many have the field
	vals   map[string]string
}

// lists writes out the lists that an expression uses, as two versions of the
// rules may give them different contents.
func (r *rules) lists(e *lang.Expr) string {
	var s strings.Builder
	e.Walk(func(e *lang.Expr) {
		if e.Op == "list" {
			s.WriteString(r.p.Lists[e.Text].String())
		}
	})
	return s.String()
}

func (r *rules) past(a *lang.Agg, at spot) *past {
	p := &past{event: at.event, stream: a.Stream, by: slices.Sorted(slices.Values(a.By)), window: a.Window, fields: map[string]*pastField{}}
	if o := r.p.Outcomes[a.Stream]; o != nil {
		for i, x := range r.giving(o.Name) {
			if i == 0 {
				p.only = x.On
			} else if p.only != x.On {
				p.only = ""
			}
		}
		p.where = []string{o.String()}
	}
	if a.Where != nil {
		conds := []*lang.Expr{a.Where}
		if a.Where.Op == "and" {
			conds = a.Where.Args
		}
		for _, c := range conds {
			p.where = append(p.where, c.String()+r.lists(c))
		}
		slices.Sort(p.where)
	}
	p.key = fmt.Sprintf("past %s %s %v %q %d", p.event, p.stream, p.by, p.where, p.window)
	for _, q := range r.pasts {
		if q.key == p.key {
			return q
		}
	}
	p.n = r.unknownInt(p.key)
	r.assert("(>= %s 0)", p.n)
	for _, by := range p.by {
		if d := r.field(at.i, at.event, by).def; d != "true" {
			r.assert("(or %s (= %s 0))", d, p.n)
		}
	}
	for _, q := range r.pasts {
		if p.within(q) {
			r.assert("(<= %s %s)", p.n, q.n)
		}
		if q.within(p) {
			r.assert("(<= %s %s)", q.n, p.n)
		}
	}
	r.pasts = append(r.pasts, p)
	return p
}

func (w *world) unknownInt(name string) string {
	id := quoted(name)
	w.declare(id, "Int")
	return id
}

// within says that every event of p is also one of q.
func (p *past) within(q *past) bool {
	if p.event != q.event || p.window > q.window {
		return false
	}
	for _, by := range q.by {
		if !slices.Contains(p.by, by) {
			return false
		}
	}
	if p.stream != q.stream {
		return p.only == q.stream && len(q.where) == 0
	}
	for _, c := range q.where {
		if !slices.Contains(p.where, c) {
			return false
		}
	}
	return true
}

func (r *rules) pastField(p *past, name string, f *lang.Field) *pastField {
	if x := p.fields[name]; x != nil {
		return x
	}
	x := &pastField{have: p.n, vals: map[string]string{}}
	if f.Type == lang.Number {
		lo, hi := f.Range()
		x.lo, x.hi = int64(lo), int64(hi)
	}
	if f.Optional {
		x.have = r.unknownInt(p.key + " have " + name)
		r.assert("(<= 0 %s %s)", x.have, p.n)
		for _, q := range r.pasts {
			y := q.fields[name]
			if y != nil && p.stream == q.stream && p.within(q) {
				r.assert("(<= %s %s)", x.have, y.have)
			}
			if y != nil && p.stream == q.stream && q.within(p) {
				r.assert("(<= %s %s)", y.have, x.have)
			}
		}
	}
	p.fields[name] = x
	return x
}

// earlier is what an aggregate says about the earlier events alone.
func (r *rules) earlier(p *past, a *lang.Agg, f *lang.Field) (val, have string) {
	if a.Fn == "count" {
		return fmt.Sprintf("(* %d %s)", lang.One, p.n), p.n
	}
	x := r.pastField(p, a.Field, f)
	if v := x.vals[a.Fn]; v != "" {
		return v, x.have
	}
	v := r.unknownInt(p.key + " " + a.Fn + " " + a.Field)
	x.vals[a.Fn] = v
	lo, hi := integer(x.lo), integer(x.hi)
	switch a.Fn {
	case "sum":
		r.assert("(<= (* %s %s) %s (* %s %s))", lo, x.have, v, hi, x.have)
		if f.Whole {
			r.assert("(= (mod %s %d) 0)", v, lang.One)
		}
	case "distinct":
		r.assert("(<= 0 %s (* %d %s))", v, lang.One, x.have)
		r.assert("(= (mod %s %d) 0)", v, lang.One)
		r.assert("(=> (> %s 0) (>= %s %d))", x.have, v, lang.One)
	default:
		r.assert("(<= %s %s %s)", lo, v, hi)
		if m := x.vals["min"]; m != "" && a.Fn != "min" {
			r.assert("(=> (> %s 0) (<= %s %s))", x.have, m, v)
		}
		if m := x.vals["max"]; m != "" && a.Fn != "max" {
			r.assert("(=> (> %s 0) (>= %s %s))", x.have, m, v)
		}
		if m := x.vals["avg"]; m != "" {
			r.assert("(=> (> %s 0) (%s %s %s))", x.have, map[string]string{"min": "<=", "max": ">="}[a.Fn], v, m)
		}
	}
	for _, q := range r.pasts {
		y := q.fields[a.Field]
		if q == p || q.stream != p.stream || y == nil || y.vals[a.Fn] == "" {
			continue
		}
		if p.within(q) {
			r.fewer(a.Fn, x, y)
		}
		if q.within(p) {
			r.fewer(a.Fn, y, x)
		}
	}
	return v, x.have
}

// fewer compares two aggregates where the events of x are among those of y.
func (w *world) fewer(fn string, x, y *pastField) {
	a, b := x.vals[fn], y.vals[fn]
	switch {
	case fn == "distinct" || fn == "sum" && x.lo >= 0:
		w.assert("(<= %s %s)", a, b)
	case fn == "sum" && x.hi <= 0 || fn == "min":
		w.assert("(=> (> %s 0) (>= %s %s))", x.have, a, b)
	case fn == "max":
		w.assert("(=> (> %s 0) (<= %s %s))", x.have, a, b)
	}
}

// unknown reads an aggregate in a proof: the earlier events, of which little
// is known, and the current one, of which everything is.
func (r *rules) unknown(a *lang.Agg, at spot) term {
	p := r.past(a, at)
	var f *lang.Field
	if ev := r.p.Events[a.Stream]; ev != nil {
		f = lang.FieldOf(ev.Fields, a.Field)
	} else {
		f = lang.FieldOf(r.p.Outcomes[a.Stream].Fields, a.Field)
	}
	val, have := r.earlier(p, a, f)
	if r.hope != nil {
		r.hope(p, a.Fn, val)
	}
	m, v := r.member(a, at, at.i)
	now := and(m, v.def)
	out := term{t: lang.Number, def: "true"}
	switch a.Fn {
	case "count":
		out.s = fmt.Sprintf("(+ %s (ite %s %d 0))", val, m, lang.One)
	case "sum":
		out.s = fmt.Sprintf("(+ %s (ite %s %s 0))", val, now, v.s)
	case "distinct":
		id := quoted(p.key + " new " + a.Field)
		if !r.done[id] {
			r.done[id] = true
			r.declare(id, "Bool")
			r.assert("(or %s (> %s 0))", id, have)
		}
		out.s = fmt.Sprintf("(+ %s (ite (and %s %s) %d 0))", val, now, id, lang.One)
	case "avg":
		id := r.id("avg %s %s %v", p.key, a.Field, at.decided)
		if !r.done[id] {
			r.done[id] = true
			r.declare(quoted(id), "Int")
			lo, hi := f.Range()
			r.assert("(<= %s %s %s)", integer(int64(lo)), quoted(id), integer(int64(hi)))
			r.assert("(=> (not %s) (= %s %s))", now, quoted(id), val)
			r.assert("(=> (and %s (= %s 0)) (= %s %s))", now, have, quoted(id), v.s)
		}
		out.s, out.def = quoted(id), or(now, "(> "+have+" 0)")
	default:
		op := map[string]string{"min": "<", "max": ">"}[a.Fn]
		out.s = fmt.Sprintf("(ite (and %s (or (= %s 0) (%s %s %s))) %s %s)", now, have, op, v.s, val, v.s, val)
		out.def = or(now, "(> "+have+" 0)")
	}
	return out
}

// induction returns what may be assumed about the past when we look for the
// first event that makes an aggregate exceed a limit. The last earlier event
// in the group did not exceed it, and since then events can only have left the
// window. This needs an aggregate that never grows when events leave.
func (r *rules) induction(on string, a *lang.Agg, op string, limit lang.Num) {
	source := a.Stream
	lo := int64(0)
	if o := r.p.Outcomes[a.Stream]; o != nil {
		source = ""
		for i, x := range r.giving(o.Name) {
			if i == 0 {
				source = x.On
			} else if source != x.On {
				return
			}
		}
		if f := lang.FieldOf(o.Fields, a.Field); f != nil {
			l, _ := f.Range()
			lo = int64(l)
		}
	} else if f := lang.FieldOf(r.p.Events[a.Stream].Fields, a.Field); f != nil {
		l, _ := f.Range()
		lo = int64(l)
	}
	if source != on || a.Fn != "count" && a.Fn != "distinct" && (a.Fn != "sum" || lo < 0) {
		return
	}
	about := r.past(a, spot{0, on, true})
	seen := false
	r.hope = func(p *past, fn, val string) {
		if p != about || fn != a.Fn || seen {
			return
		}
		seen = true
		less := map[string]string{">": "<=", ">=": "<"}[op]
		r.assert("(or (= %s 0) (%s %s %s))", val, less, val, integer(int64(limit)))
	}
}
