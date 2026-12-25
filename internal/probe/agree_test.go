package probe

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
)

const everything = `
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
rule lockout on login when count(login by user where not success and not got allow, 10s) >= 3 then lock
rule cross on order when count(login by user where country in risky, 20s) > 0 or total > 90 then flag(total / 4)
rule spread on login when distinct(login.country by user, 15s) >= 3 and not (min(login.risk by user, 15s) > 0) then flag(risk * 2)
rule calm on login when avg(login.risk by country, 30s) <= 0.5 and max(login.risk by user, 9s) < 4 then allow
rule again on login when count(lock by user, 30s) > 0 or sum(flag.score by user, 20s) > 20 then lock
rule words on login when starts_with(country, "X") and has(risk) and risk / -3 - 1 > -1 and hour() >= 12 then flag(-1)
table size on order when total, weekday() then flag
  | >= 80 | any | 3 |
  | 10..80 | < 2 | -1 |
never too_many on login when count(login by user where not success and not got lock, 20s) > 3
most owed on order of sum(order.total by user where not got flag, 30s)
most mean on login of avg(login.risk by user where got flag, 25s)
`

// The encoder says again, in another language, what the engine does. Here the
// solver gets a sequence without unknowns and must find no difference.
func TestAgreesWithEngine(t *testing.T) {
	o, p := options(t), load(t, everything)
	for seed := range uint64(40) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(seed, 7))
			n := 10
			w := newWorld(n, false, p)
			rs := &rules{world: w, p: p}
			pool := []string{"ann", "bob", "XX", "YY", "X"}
			id := func(s string) string {
				if i := slices.Index(w.lits, s); i >= 0 {
					return fmt.Sprint(i)
				}
				return fmt.Sprint(len(w.lits) + slices.Index(pool, s))
			}
			at := 43_190 - r.IntN(40) // just before noon on Monday
			x := engine.New(p)
			start := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
			w.out.Reset() // the first time is not 0 here
			var differs []string
			for i := range n {
				fmt.Fprintf(&w.out, "(define-fun t%d () Int %d)\n(define-fun k%d () Int %%k%d%%)\n", i, at, i, i)
				e := &engine.Event{Type: "login", At: start.Add(time.Duration(at) * time.Second), Fields: map[string]engine.Value{}}
				if r.IntN(3) == 0 {
					e.Type = "order"
				}
				at += r.IntN(5)
				text := strings.Replace(w.out.String(), fmt.Sprintf("%%k%d%%", i), fmt.Sprint(slices.Index(w.kinds, e.Type)), 1)
				w.out.Reset()
				w.out.WriteString(text)
				for _, f := range p.Events[e.Type].Fields {
					v := w.field(i, e.Type, f.Name)
					if f.Optional {
						there := r.IntN(4) > 0
						w.assert("(= %s %v)", v.def, there)
						if !there {
							continue
						}
					}
					x := engine.Value{Type: f.Type}
					switch f.Type {
					case lang.Bool:
						x.Bool = r.IntN(3) == 0
						w.assert("(= %s %v)", v.s, x.Bool)
					case lang.Text:
						x.Text = pool[r.IntN(len(pool))]
						if f.Name == "user" {
							x.Text = pool[r.IntN(2)]
						}
						w.assert("(= %s %s)", v.s, id(x.Text))
					case lang.Number:
						lo, hi := f.Range()
						x.Num = lo + lang.Num(r.Int64N(int64(hi-lo)+1))
						w.assert("(= %s %s)", v.s, integer(int64(x.Num)))
					}
					e.Fields[f.Name] = x
				}
				d := x.Decide(e)
				for _, out := range p.File.Outcomes {
					g := rs.given(out.Name, i)
					differs = append(differs, fmt.Sprintf("(not (= %s %v))", g, d.Has(out.Name)))
					for _, got := range d.Given {
						if got.Outcome == "flag" && out.Name == "flag" {
							differs = append(differs, fmt.Sprintf("(not (= %s %s))", rs.valueOf(out, 0, i).s, integer(int64(got.Values[0].Num))))
						}
					}
				}
				for _, pr := range p.File.Promises {
					if pr.On != e.Type {
						continue
					}
					v := rs.expr(pr.Expr, spot{i, pr.On, true})
					if pr.Kind == "never" {
						differs = append(differs, fmt.Sprintf("(not (= %s %v))", v.holds(), slices.Contains(d.Broken, pr.Name)))
					} else if got, ok := d.Values[pr.Name]; ok {
						differs = append(differs, fmt.Sprintf("(not (and %s (= %s %s)))", v.def, v.s, integer(int64(got.Num))))
					} else {
						differs = append(differs, v.def)
					}
				}
			}
			for _, d := range []struct{ goal, want string }{{"true", "sat"}, {or(differs...), "unsat"}} {
				a, err := solve(t.Context(), o.fill().Solver, w.out.String()+"(assert "+d.goal+")\n", nil, 20*time.Second)
				if err != nil || a.status != d.want {
					t.Fatalf("%v, %v, want %s", a, err, d.want)
				}
			}
		})
	}
}

// What is proved must also be impossible in a search. The rules are random, so
// most of them make no sense, which is the point.
func TestProofsAreRight(t *testing.T) {
	o := options(t)
	r := rand.New(rand.NewPCG(3, 3))
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	agg := func(got bool) string {
		stream, field := "pay", "amount"
		if r.IntN(3) == 0 {
			stream, field = "flag", "score"
		}
		by := pick("", " by user", " by user", " by user, shop")
		fn := pick("count", "sum", "min", "max", "avg", "distinct")
		s := fn + "(" + stream
		if fn != "count" {
			s += "." + field
		}
		s += by
		if stream == "pay" {
			conds := []string{"amount > 1", "good", "not good"}
			if got {
				conds = append(conds, "not got flag", "got flag", "not got stop")
			}
			switch r.IntN(3) {
			case 0:
				s += " where " + pick(conds...)
			case 1:
				s += " where " + pick(conds...) + " and " + pick(conds...)
			}
		}
		return s + ", " + pick("5s", "9s", "20s") + ")"
	}
	compare := func(got bool) string {
		return agg(got) + " " + pick(">", ">=", "<", "<=", "=") + " " + pick("0", "1", "2", "3", "-1")
	}
	type tried struct {
		src    string
		p      *lang.Program
		proven int
	}
	var all []*tried
	for range 120 {
		src := `event pay { user text optional
 shop text
 amount number ` + pick("-2..3", "0..3", "0..3 whole", "-3..0") + pick("", " optional") + `
 good bool }
outcome stop
outcome flag(score number ` + pick("0..2", "-2..2") + `) ` + pick("", "excludes stop") + `
rule a on pay when ` + compare(true) + ` then flag(` + pick("1", "amount", "2") + `)
rule b on pay when ` + compare(true) + ` and ` + compare(false) + ` then stop
rule c on pay when ` + pick("good", "amount > 1", "user = shop") + ` or ` + compare(true) + ` then flag(` + pick("0", "amount") + `)
never x on pay when ` + pick(agg(true)+pick(" > ", " >= ")+pick("0", "1", "2"), compare(true)+" and "+compare(true)) + "\n"
		all = append(all, &tried{src: src, p: load(t, src)})
	}
	t.Run("all", func(t *testing.T) {
		for i, x := range all {
			t.Run(fmt.Sprint(i), func(t *testing.T) {
				t.Parallel()
				limited := o
				limited.Events, limited.Budget = 5, 4*time.Second
				rs, err := Check(t.Context(), x.p, limited)
				if err != nil {
					t.Fatal(err)
				}
				for _, res := range rs {
					if strings.Contains(res.Message, "disagree about") {
						t.Errorf("%s\n%s", res.Message, x.src)
					}
					if res.Proven {
						x.proven++
					}
				}
				// Many random sequences cannot contradict a proof either.
				broken, matched := simulate(x.p, 300)
				for _, res := range rs {
					if res.Proven && (res.Check == "promise" && broken || res.Check == "rule" && strings.Contains(res.Message, "never apply") && matched[res.Name]) {
						t.Errorf("%s %s is said to be proved, but is wrong:\n%s", res.Check, res.Name, x.src)
					}
				}
			})
		}
	})
	n := 0
	for _, x := range all {
		n += x.proven
	}
	if n < 40 {
		t.Errorf("only %d proofs were tested", n)
	}
	t.Logf("%d proofs", n)
}

func simulate(p *lang.Program, runs int) (broken bool, matched map[string]bool) {
	matched = map[string]bool{}
	for seed := range runs {
		r := rand.New(rand.NewPCG(uint64(seed), 11))
		x := engine.New(p)
		at := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
		pool := []string{"a", "b"}
		for range 40 {
			at = at.Add(time.Duration(r.IntN(6)*r.IntN(4)) * time.Second)
			f := p.Events["pay"].Fields[2]
			lo, hi := f.Range()
			e := &engine.Event{Type: "pay", At: at, Fields: map[string]engine.Value{
				"shop": {Type: lang.Text, Text: pool[r.IntN(2)]}, "good": {Type: lang.Bool, Bool: r.IntN(2) == 0},
			}}
			if r.IntN(5) > 0 {
				e.Fields["user"] = engine.Value{Type: lang.Text, Text: pool[r.IntN(2)]}
			}
			if !f.Optional || r.IntN(4) > 0 {
				e.Fields["amount"] = engine.Value{Type: lang.Number, Num: lo + lang.Num(r.IntN(int((hi-lo)/lang.One)+1))*lang.One}
			}
			d := x.Decide(e)
			broken = broken || len(d.Broken) > 0
			for _, m := range d.Matched {
				matched[m] = true
			}
		}
	}
	return broken, matched
}
