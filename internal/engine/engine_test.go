package engine

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

const mixed = `
event login { user text optional
  country text
  success bool
  risk number -5..5 optional }
event order { user text
  total number 0..100 }
outcome lock
outcome flag(score number -20..20)
outcome allow excludes lock
list risky = ["XX", "YY"]
rule lockout on login "too many" when count(login by user where not success and not got allow, 10s) >= 3 then lock
rule cross on order when count(login by user where country in risky, 20s) > 0 or total > 90 then flag(total / 4)
rule spread on login when distinct(login.country by user, 15s) >= 3 and not (min(login.risk by user, 15s) > 0) then flag(risk * 2)
rule calm on login when avg(login.risk by country, 30s) <= 0.5 and max(login.risk by user, 9s) < 4 then allow
rule again on login when count(lock by user, 30s) > 0 or sum(flag.score by user, 20s) > 20 then lock
table size on order when total, hour() then flag
  | >= 80 | any | 3 |
  | 10..80 | < 12 | -1 |
never too_many on login when count(login by user where not success and not got lock, 20s) > 3
most owed on order of sum(order.total by user where not got flag, 30s)
`

func load(t testing.TB, src string) *lang.Program {
	t.Helper()
	p, err := lang.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// slow is a second engine, written to be obviously right: it keeps every
// event and works everything out from the beginning.
type slow struct {
	p   *lang.Program
	log []logged
}

type logged struct {
	e     *Event
	now   int64
	given []Given
}

func (o *slow) value(e *lang.Expr, cur logged, got []Given, decided bool) Value {
	arg := func(i int) Value { return o.value(e.Args[i], cur, got, decided) }
	num := func(n lang.Num) Value { return Value{Type: lang.Number, Num: n} }
	switch e.Op {
	case "num":
		return num(e.Num)
	case "text":
		return Value{Type: lang.Text, Text: e.Text}
	case "field":
		return cur.e.Fields[e.Text]
	case "got":
		return boolean((&Decision{Given: got}).Has(e.Text))
	case "and", "or":
		for i := range e.Args {
			if arg(i).Bool == (e.Op == "or") {
				return boolean(e.Op == "or")
			}
		}
		return boolean(e.Op == "and")
	case "not":
		return boolean(!arg(0).Bool)
	case "in":
		items := e.Args[1].Args
		if e.Args[1].Op == "list" {
			items = o.p.Lists[e.Args[1].Text].Items
		}
		for _, it := range items {
			if arg(0) == (Value{Type: lang.Text, Text: it.Text}) {
				return boolean(true)
			}
		}
		return boolean(false)
	case "call":
		return num(lang.Num(time.UnixMilli(cur.now).UTC().Hour()) * lang.One)
	case "agg":
		return o.agg(e.Agg, cur, decided)
	}
	a, b := arg(0), arg(1)
	if a.Type == "" || b.Type == "" {
		return Value{Bool: false}
	}
	switch e.Op {
	case "*":
		return num(a.Num.Mul(b.Num))
	case "/":
		q, _ := a.Num.Div(b.Num)
		return num(q)
	}
	return boolean(compare(e.Op, a, b))
}

func (o *slow) agg(a *lang.Agg, cur logged, decided bool) Value {
	log := o.log
	if !decided {
		log = append(log[:len(log):len(log)], cur)
	}
	n, distinct := 0, map[Value]bool{}
	var vals []lang.Num
	for _, l := range log {
		if l.now <= cur.now-a.Window.Duration().Milliseconds() {
			continue
		}
		same := true
		for _, by := range a.By {
			x, ok := cur.e.Fields[by]
			y, ok2 := l.e.Fields[by]
			same = same && ok && ok2 && x == y
		}
		var v Value
		if out := o.p.Outcomes[a.Stream]; out != nil {
			hit := false
			for _, g := range l.given {
				if g.Outcome == a.Stream {
					hit = true
					if a.Field != "" {
						v = g.Values[0]
					}
				}
			}
			same = same && hit
		} else {
			same = same && l.e.Type == a.Stream && (a.Where == nil || o.value(a.Where, l, l.given, true).Bool)
			v = l.e.Fields[a.Field]
		}
		if !same {
			continue
		}
		n++
		if v.Type != "" {
			vals = append(vals, v.Num)
			distinct[v] = true
		}
	}
	out := Value{Type: lang.Number}
	var sum lang.Num
	for _, v := range vals {
		sum += v
	}
	switch a.Fn {
	case "count":
		out.Num = lang.Num(n) * lang.One
	case "distinct":
		out.Num = lang.Num(len(distinct)) * lang.One
	case "sum":
		out.Num = sum
	default:
		if len(vals) == 0 {
			return Value{}
		}
		out.Num = vals[0]
		for _, v := range vals {
			if a.Fn == "min" {
				out.Num = min(out.Num, v)
			} else {
				out.Num = max(out.Num, v)
			}
		}
		if a.Fn == "avg" {
			out.Num = sum.Mul(lang.One) / lang.Num(len(vals))
			if sum < 0 && sum%lang.Num(len(vals)) != 0 {
				out.Num--
			}
		}
	}
	return out
}

func (o *slow) decide(e *Event, now int64) (given []Given, broken []string, values map[string]Value) {
	cur := logged{e: e, now: now}
	d := Decision{}
	tables := map[string]bool{}
	for _, r := range o.p.Rules {
		if r.On != e.Type || tables[r.Table] || !o.value(r.When, cur, nil, false).Bool {
			continue
		}
		tables[r.Table] = r.Table != ""
		ok, g := !d.Has(r.Then.Outcome), Given{Outcome: r.Then.Outcome, Rule: r.Name}
		for i, a := range r.Then.Args {
			v := o.value(a, cur, nil, false)
			ok = ok && v.Type != "" && inRange(o.p.Outcomes[g.Outcome].Fields[i], v.Num) == nil
			g.Values = append(g.Values, v)
		}
		if ok {
			d.Given = append(d.Given, g)
		}
	}
	for _, name := range []string{"lock", "flag", "allow"} { // as declared
		for _, g := range d.Given {
			if g.Outcome == name && (name != "allow" || !d.Has("lock")) {
				cur.given = append(cur.given, g)
			}
		}
	}
	o.log = append(o.log, cur)
	values = map[string]Value{}
	for _, p := range o.p.File.Promises {
		if p.On != e.Type {
			continue
		}
		if v := o.value(p.Expr, cur, nil, true); p.Kind == "most" {
			values[p.Name] = v
		} else if v.Bool {
			broken = append(broken, p.Name)
		}
	}
	return cur.given, broken, values
}

func randomEvent(r *rand.Rand, at time.Time) *Event {
	pick := func(s ...string) Value { return Value{Type: lang.Text, Text: s[r.IntN(len(s))]} }
	num := func(lo, hi int) Value {
		return Value{Type: lang.Number, Num: lang.Num(lo)*lang.One + lang.Num(r.IntN((hi-lo)*int(lang.One)+1))}
	}
	if r.IntN(3) == 0 {
		return &Event{Type: "order", At: at, Fields: map[string]Value{"user": pick("a", "b", "c"), "total": num(0, 100)}}
	}
	e := &Event{Type: "login", At: at, Fields: map[string]Value{"country": pick("IN", "XX", "YY", "US"), "success": boolean(r.IntN(3) == 0)}}
	if r.IntN(10) > 0 {
		e.Fields["user"] = pick("a", "b", "c")
	}
	if r.IntN(4) > 0 {
		e.Fields["risk"] = num(-5, 5)
	}
	return e
}

func TestAgreesWithSlowEngine(t *testing.T) {
	p := load(t, mixed)
	fired := map[string]int{}
	for seed := range uint64(150) {
		r := rand.New(rand.NewPCG(seed, 1))
		x, o := New(p), &slow{p: p}
		clock := time.Date(2026, 1, 1, 11, 59, 0, 0, time.UTC)
		now := int64(0)
		for i := range 120 {
			clock = clock.Add(time.Duration(r.IntN(5)-1) * 500 * time.Millisecond) // sometimes late
			now = max(now, clock.UnixMilli())
			e := randomEvent(r, clock)
			given, broken, values := o.decide(e, now)
			d := x.Decide(e)
			var got, want []string
			for _, g := range d.Given {
				got = append(got, fmt.Sprint(g.Outcome, g.Rule, g.Values))
				fired[g.Rule]++
			}
			for _, g := range given {
				want = append(want, fmt.Sprint(g.Outcome, g.Rule, g.Values))
			}
			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(d.Broken, broken) || d.Values["owed"] != values["owed"] {
				t.Fatalf("seed %d, event %d %v\ngot  %v %v %v\nwant %v %v %v", seed, i, e, got, d.Broken, d.Values, want, broken, values)
			}
			for _, b := range d.Broken {
				fired[b]++
			}
			if r.IntN(40) == 0 { // a restart must not change anything
				x = New(p)
				for _, l := range o.log {
					x.Restore(l.e, l.given)
				}
				x.clock = now
			}
		}
	}
	for _, name := range []string{"lockout", "cross", "spread", "calm", "again", "size#1", "size#2", "too_many"} {
		if fired[name] < 10 {
			t.Errorf("%s fired only %d times, so it was not tested", name, fired[name])
		}
	}
}

func TestReasons(t *testing.T) {
	x := New(load(t, mixed))
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var d Decision
	for i := range 3 {
		e, err := Decode(x.Program, []byte(`{"type":"login","fields":{"user":"a","country":"IN","success":false,"risk":5}}`), at.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatal(err)
		}
		d = x.Decide(e)
	}
	if len(d.Given) != 1 || d.Given[0].Rule != "lockout" || d.Given[0].Note != "too many" || d.Given[0].Why[0].Value.Num != 3*lang.One {
		t.Errorf("decision = %+v", d)
	}
}

func TestDecodeRejects(t *testing.T) {
	p := load(t, mixed)
	for in, want := range map[string]string{
		`{"type":"x"}`: "no event", `{"type":"order","fields":{"user":"a"}}`: "total is missing",
		`{"type":"order","fields":{"user":"a","total":101}}`:       "not within",
		`{"type":"order","fields":{"user":1,"total":1}}`:           "user",
		`{"type":"order","fields":{"user":"a","total":1,"x":1}}`:   "no field x",
		`{"type":"order","fields":{"user":"a","total":0.00001}}`:   "decimal",
		`{"type":"order","at":"0001-01-01T00:00:00Z","fields":{}}`: "out of range",
		`{"type":"order","fields":{"user":"a\u0000","total":1}}`:   "user: a text cannot hold",
		`{"type":"order","id":"\u0000","fields":{}}`:               "id: a text cannot hold",
		`[]`: "cannot unmarshal", `{"typ":"order"}`: "unknown field",
	} {
		if _, err := Decode(p, []byte(in), time.Now()); !errors.Is(err, ErrEvent) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func TestIdleGroupsAreForgotten(t *testing.T) {
	x := New(load(t, `event a { k text }
outcome o
rule r on a when count(a by k, 10s) > 3 then o`))
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 50_000 {
		x.Decide(&Event{Type: "a", At: at.Add(time.Duration(i) * time.Second), Fields: map[string]Value{"k": {Type: lang.Text, Text: fmt.Sprint(i)}}})
	}
	if n := x.Groups(); n > 5000 {
		t.Errorf("%d groups are in memory, of which 10 matter", n)
	}
}

func BenchmarkDecide(b *testing.B) {
	x := New(load(b, mixed))
	r := rand.New(rand.NewPCG(1, 1))
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	events := make([]*Event, 1<<14)
	for i := range events {
		events[i] = randomEvent(r, at)
		if u, ok := events[i].Fields["user"]; ok {
			u.Text = fmt.Sprint(r.IntN(10_000))
			events[i].Fields["user"] = u
		}
	}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		e := *events[i&(1<<14-1)]
		e.At = at.Add(time.Duration(i) * time.Millisecond)
		x.Decide(&e)
	}
}
