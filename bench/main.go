// Command bench measures how well the check finds planted loopholes.
//
// Each case is a small set of rules whose right answer follows from its
// numbers, by the arithmetic next to each family below. The solver is not used
// to decide what is right. For comparison, a random tester gets the same rules
// and tries sequences of events, built from the values in the rules.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/probe"
)

type domain struct {
	event, who, other, amount, bad, stop string
}

var domains = []domain{
	{"login", "account", "address", "risk", "failed", "lock"},
	{"reading", "machine", "site", "vibration", "hot", "shutdown"},
	{"payment", "card", "merchant", "amount", "online", "block"},
}

func (d domain) head() string {
	return fmt.Sprintf("event %s {\n  %s text\n  %s text\n  %s number 0..1000 whole\n  %s bool\n}\noutcome %s\n", d.event, d.who, d.other, d.amount, d.bad, d.stop)
}

type sample struct {
	family string
	src    string
	next   string // a second version, for changes
	name   string // of the promise or rule
	flawed bool
	needs  int // events in the shortest example, if known
}

func ceil(a, b int) int { return (a + b - 1) / b }

var windows = []int{60, 300, 600, 1800, 3600, 7200, 21600, 43200, 86400}

func cases(r *rand.Rand, n int) (out []sample) {
	pick := func(xs ...int) int { return xs[r.IntN(len(xs))] }
	families := []func(d domain) sample{
		// A rule lets N-1 bad events pass in each window W. In a longer time P
		// that is N-1 for each window that begins in it.
		func(d domain) sample {
			w, p, limit := pick(windows...), pick(windows...), 2+r.IntN(5)
			through := (limit - 1) * ceil(p, w)
			m := max(limit-1, min(18, through)) + pick(-1, 0, 0, 3)
			m = max(1, m)
			return sample{"count over time", d.head() + fmt.Sprintf("rule limit on %[1]s when count(%[1]s by %[2]s where %[3]s, %[5]ds) >= %[6]d then %[4]s\nnever promise on %[1]s when count(%[1]s by %[2]s where %[3]s and not got %[4]s, %[7]ds) > %[8]d",
				d.event, d.who, d.bad, d.stop, w, limit, p, m), "", "promise", through > m, m + 1}
		},
		// The same with a sum: at most C passes in each window.
		func(d domain) sample {
			w, p, c := pick(windows...), pick(windows...), 100*(1+r.IntN(20))
			m := c * pick(1, 1, 2, 3, 5)
			most := c * ceil(p, w)
			return sample{"sum over time", d.head() + fmt.Sprintf("rule limit on %[1]s when sum(%[1]s.%[2]s by %[3]s where not got %[4]s, %[5]ds) > %[6]d then %[4]s\nnever promise on %[1]s when sum(%[1]s.%[2]s by %[3]s where not got %[4]s, %[7]ds) > %[8]d",
				d.event, d.amount, d.who, d.stop, w, c, p, m), "", "promise", most > m, 0}
		},
		// Layers of limits, as real rule sets have them. In a day pass at most
		// N-1 events for each short window, and at most L-1 because of the day.
		func(d domain) sample {
			w, n, day := pick(3600, 7200, 14400, 21600, 28800), 3+r.IntN(4), 8+r.IntN(13)
			through := min((n-1)*ceil(86400, w), day-1)
			m := through - r.IntN(2) // exactly the most, or one less
			return sample{"layers of limits", d.head() + fmt.Sprintf("rule short on %[1]s when count(%[1]s by %[2]s where %[3]s, %[5]ds) >= %[6]d then %[4]s\nrule long on %[1]s when count(%[1]s by %[2]s where %[3]s, 1d) >= %[7]d then %[4]s\nrule wide on %[1]s when distinct(%[1]s.%[8]s by %[2]s, 1h) > 3 then %[4]s\nrule large on %[1]s when %[9]s > 900 then %[4]s\nnever promise on %[1]s when count(%[1]s by %[2]s where %[3]s and not got %[4]s, 1d) > %[10]d",
				d.event, d.who, d.bad, d.stop, w, n, day, d.other, d.amount, m), "", "promise", through > m, m + 1}
		},
		// A limit for each pair, or for another field, does not limit one of
		// them. A limit for everyone together does.
		func(d domain) sample {
			limit := 2 + r.IntN(6)
			by := []string{" by " + d.who, " by " + d.other, " by " + d.who + ", " + d.other, ""}[r.IntN(4)]
			return sample{"wrong group", d.head() + fmt.Sprintf("rule limit on %[1]s when count(%[1]s%[2]s where %[3]s, 1h) >= %[5]d then %[4]s\nnever promise on %[1]s when count(%[1]s by %[6]s where %[3]s and not got %[4]s, 1h) >= %[5]d",
				d.event, by, d.bad, d.stop, limit, d.who), "", "promise", strings.Contains(by, d.other), limit}
		},
		// A rule about large values can be passed with several small ones,
		// unless a second rule looks at the sum.
		func(d domain) sample {
			one := 100 * (2 + r.IntN(7))
			total := one * (1 + r.IntN(4))
			src := d.head() + fmt.Sprintf("rule large on %[1]s when %[2]s > %[4]d then %[3]s\n", d.event, d.amount, d.stop, one)
			sum := r.IntN(2) == 0
			if sum {
				src += fmt.Sprintf("rule total on %[1]s when sum(%[1]s.%[2]s by %[5]s, 1d) > %[4]d then %[3]s\n", d.event, d.amount, d.stop, total, d.who)
			}
			return sample{"split into small parts", src + fmt.Sprintf("never promise on %[1]s when sum(%[1]s.%[2]s by %[5]s where not got %[3]s, 1d) > %[4]d", d.event, d.amount, d.stop, total, d.who), "", "promise", !sum, total/one + 1}
		},
		// "The first event is large" can be passed with a small one before it.
		func(d domain) sample {
			x := 100 * (2 + r.IntN(7))
			first := []string{fmt.Sprintf("count(%s by %s, 7d) = 1 and ", d.event, d.who), ""}[r.IntN(2)]
			return sample{"first event only", d.head() + fmt.Sprintf("rule first on %[1]s when %[5]s%[2]s > %[4]d then %[3]s\nnever promise on %[1]s when %[2]s > %[4]d and not count(%[3]s by %[6]s, 1s) > 0", d.event, d.amount, d.stop, x, first, d.who), "", "promise", first != "", 2}
		},
		// More in a short time than in a long one is impossible.
		func(d domain) sample {
			a, b, n, m := pick(windows...), pick(windows...), 1+r.IntN(6), 1+r.IntN(6)
			// at least n in a, fewer than m in b: possible if some are outside of b, or n < m
			return sample{"rule that never applies", d.head() + fmt.Sprintf("rule suspect on %[1]s when count(%[1]s by %[2]s, %[4]ds) >= %[5]d and count(%[1]s by %[2]s, %[6]ds) < %[7]d then %[3]s", d.event, d.who, d.stop, a, n, b, m), "", "suspect", m == 1 || n >= m && a <= b, 0}
		},
		// A rule is idle if another one applies whenever it does.
		func(d domain) sample {
			x, y := 100*r.IntN(9), 100*r.IntN(9)
			w, v := pick(windows...), pick(windows...)
			// sum over w > x follows from sum over v > y if w >= v and x <= y
			return sample{"rule without effect", d.head() + fmt.Sprintf("rule broad on %[1]s when sum(%[1]s.%[2]s by %[3]s, %[5]ds) > %[6]d then %[4]s\nrule suspect on %[1]s when sum(%[1]s.%[2]s by %[3]s, %[7]ds) > %[8]d then %[4]s", d.event, d.amount, d.who, d.stop, w, x, v, y), "", "suspect", w >= v && x <= y, 0}
		},
		// Two versions that differ in the text only, or really.
		func(d domain) sample {
			n, w := 2+r.IntN(6), pick(windows...)
			rule := func(cond string) string {
				return d.head() + fmt.Sprintf("rule limit on %s when %s then %s", d.event, cond, d.stop)
			}
			count := func(w int) string { return fmt.Sprintf("count(%s by %s, %ds)", d.event, d.who, w) }
			old := rule(fmt.Sprintf("%s >= %d", count(w), n))
			switch r.IntN(4) {
			case 0:
				return sample{"change of a version", old, rule(fmt.Sprintf("not %s < %d", count(w), n)), "", false, 0}
			case 1:
				return sample{"change of a version", old, rule(fmt.Sprintf("%s > %d", count(w), n-1)), "", false, 0}
			case 2:
				return sample{"change of a version", old, rule(fmt.Sprintf("%s > %d", count(w), n)), "", true, n}
			}
			return sample{"change of a version", old, rule(fmt.Sprintf("%s >= %d", count(w+pick(1, 60)), n)), "", true, n}
		},
	}
	for i := range n {
		f := families[i%len(families)]
		for try := 0; ; try++ {
			s := f(domains[(i/len(families))%len(domains)])
			// Take as many flawed cases as sound ones, as far as possible.
			if s.flawed == (i/len(families)%2 == 0) || try > 200 {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

type outcome struct {
	found, proved, unsure bool
	took                  time.Duration
	random                bool
	tried                 int
	err                   error
}

func judge(ctx context.Context, s sample, o probe.Options, limit time.Duration, seed uint64) (out outcome) {
	p, err := lang.Load(s.src)
	if err != nil {
		return outcome{err: err}
	}
	var q *lang.Program
	if s.next != "" {
		if q, err = lang.Load(s.next); err != nil {
			return outcome{err: err}
		}
	}
	start := time.Now()
	var rs []probe.Result
	if q != nil {
		rs, err = probe.Compare(ctx, p, q, o)
	} else {
		rs, err = probe.Check(ctx, p, o)
	}
	out.took, out.err = time.Since(start), err
	for _, r := range rs {
		switch {
		case q != nil:
			out.found = out.found || r.Level == probe.Info
			out.proved = out.proved || r.Proven
		case r.Name != s.name:
		case r.Check == "promise":
			out.found, out.proved = r.Level == probe.Problem, r.Proven
		case r.Check == "rule":
			// Here the flaw is what is proved, and an example clears the rule.
			out.found, out.proved = r.Level == probe.Warning, r.Proven || r.Level == probe.OK
			out.unsure = r.Level == probe.Warning && !r.Proven
		}
	}
	if s.name == "suspect" {
		return out // random tests cannot show that a rule never applies
	}
	out.random, out.tried = random(p, q, limit, seed)
	return out
}

// random is a tester that knows the numbers and times in the rules.
func random(p, q *lang.Program, limit time.Duration, seed uint64) (bool, int) {
	r := rand.New(rand.NewPCG(seed, 5))
	gaps, nums := []int64{0, 1, 1, 1, 2, 10}, []lang.Num{0, lang.One}
	visit := func(e *lang.Expr) {
		e.Walk(func(e *lang.Expr) {
			if e.Op == "agg" {
				w := int64(e.Agg.Window)
				gaps = append(gaps, w-1, w, w/2)
			}
			if e.Op == "num" {
				nums = append(nums, e.Num, e.Num+lang.One, e.Num/2/lang.One*lang.One)
			}
		})
	}
	for _, x := range p.Rules {
		visit(x.When)
	}
	for _, x := range p.File.Promises {
		visit(x.Expr)
	}
	def := p.File.Events[0]
	begin := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
	tried := 0
	for end := time.Now().Add(limit); time.Now().Before(end); tried++ {
		x := engine.New(p)
		var y *engine.Engine
		if q != nil {
			y = engine.New(q)
		}
		at, people := begin, 1+r.IntN(2)
		for range 40 {
			at = at.Add(time.Duration(gaps[r.IntN(len(gaps))]) * time.Second)
			e := &engine.Event{Type: def.Name, At: at, Fields: map[string]engine.Value{}}
			for _, f := range def.Fields {
				v := engine.Value{Type: f.Type}
				switch f.Type {
				case lang.Text:
					v.Text = string(rune('a' + r.IntN(people)))
				case lang.Bool:
					v.Bool = r.IntN(4) > 0
				case lang.Number:
					lo, hi := f.Range()
					v.Num = min(max(nums[r.IntN(len(nums))], lo), hi)
				}
				e.Fields[f.Name] = v
			}
			d := x.Decide(e)
			if len(d.Broken) > 0 || y != nil && len(d.Given) != len(y.Decide(e).Given) {
				return true, tried + 1
			}
		}
	}
	return false, tried
}

func main() {
	solver := flag.String("solver", "z3", "`path` of the Z3 solver")
	n := flag.Int("n", 320, "number of cases")
	sizes := flag.Bool("sizes", false, "measure how the time grows with the number of rules instead")
	seed := flag.Uint64("seed", 1, "seed of the cases")
	events := flag.Int("events", 25, "longest sequence to try")
	limit := flag.Duration("random", 2*time.Second, "time of the random tester for each case")
	flag.Parse()
	if *sizes {
		if err := grow(os.Stdout, *solver); err != nil {
			fmt.Fprintln(os.Stderr, "bench:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(os.Stdout, *solver, *n, *seed, *events, *limit); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

func run(w io.Writer, solver string, n int, seed uint64, events int, limit time.Duration) error {
	if err := probe.Available(solver); err != nil {
		return err
	}
	all := cases(rand.New(rand.NewPCG(seed, 1)), n)
	results := make([]outcome, len(all))
	slots := make(chan struct{}, max(1, runtime.NumCPU()/3))
	var wg sync.WaitGroup
	for i, s := range all {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i] = judge(context.Background(), s, probe.Options{Solver: solver, Events: events, Budget: 10 * time.Second}, limit, seed+uint64(i)) // #nosec G115 -- small
		})
	}
	wg.Wait()

	type row struct{ flawed, caught, random, comparable, sound, alarms, proved int }
	rows, names := map[string]*row{}, []string{}
	total := &row{}
	var took []time.Duration
	var notes []string
	for i, s := range all {
		r := results[i]
		if r.err != nil {
			return fmt.Errorf("case %d: %w\n%s", i, r.err, s.src)
		}
		if rows[s.family] == nil {
			rows[s.family] = &row{}
			names = append(names, s.family)
		}
		took = append(took, r.took)
		for _, x := range []*row{rows[s.family], total} {
			if s.flawed {
				x.flawed++
				x.caught += one(r.found)
				if s.name != "suspect" {
					x.comparable++
					x.random += one(r.random)
				}
			} else {
				x.sound++
				x.alarms += one(r.found)
				x.proved += one(r.proved)
			}
		}
		if r.found != s.flawed || r.random && !s.flawed {
			notes = append(notes, fmt.Sprintf("case %d, %s: flawed=%v found=%v unsure=%v random=%v needs=%d\n%s\n", i, s.family, s.flawed, r.found, r.unsure, r.random, s.needs, s.src[strings.Index(s.src, "rule "):]))
		}
	}
	slices.Sort(took)
	var b strings.Builder
	b.WriteString("| Kind of flaw | Flaws found | By random tests | False alarms | Sound cases proved |\n|---|---|---|---|---|\n")
	line := func(name string, x *row) {
		random := "–"
		if x.comparable > 0 {
			random = fmt.Sprintf("%d of %d", x.random, x.comparable)
		}
		fmt.Fprintf(&b, "| %s | %d of %d | %s | %d of %d | %d of %d |\n", name, x.caught, x.flawed, random, x.alarms, x.sound, x.proved, x.sound)
	}
	for _, name := range names {
		line(name, rows[name])
	}
	line("**All**", total)
	fmt.Fprintf(&b, "\nTime for all checks of one case: median %s, 95%% within %s, slowest %s.\n", took[len(took)/2].Round(time.Millisecond), took[len(took)*95/100].Round(time.Millisecond), took[len(took)-1].Round(time.Millisecond))
	if len(notes) > 0 {
		fmt.Fprintf(&b, "\nCases with a wrong or missing answer:\n\n%s", strings.Join(notes, "\n"))
	}
	_, err := io.WriteString(w, b.String())
	return err
}

func one(b bool) int {
	if b {
		return 1
	}
	return 0
}

// grow checks and runs larger and larger sets of rules.
func grow(w io.Writer, solver string) error {
	if _, err := io.WriteString(w, "| Rules | Time to check | Results | Decisions per second (one core) |\n|---|---|---|---|\n"); err != nil {
		return err
	}
	for _, n := range []int{5, 20, 50, 100, 200} {
		var b strings.Builder
		b.WriteString("event e {\n  a text\n  b text\n  x number 0..100000\n  bad bool\n}\noutcome stop\noutcome ask\n")
		r := rand.New(rand.NewPCG(uint64(n), 1))
		for i := range n {
			by, span := []string{"a", "b", "a, b"}[i%3], 60*(1+r.IntN(1400))
			switch i % 4 {
			case 0:
				fmt.Fprintf(&b, "rule r%d on e when count(e by %s where bad, %ds) >= %d then stop\n", i, by, span, 3+r.IntN(8))
			case 1:
				fmt.Fprintf(&b, "rule r%d on e when sum(e.x by %s, %ds) > %d then ask\n", i, by, span, 1000*(1+r.IntN(90)))
			case 2:
				fmt.Fprintf(&b, "rule r%d on e when distinct(e.b by a, %ds) > %d and x > %d then ask\n", i, span, 2+r.IntN(4), 100*r.IntN(90))
			case 3:
				fmt.Fprintf(&b, "rule r%d on e when x > %d and not bad and hour() < %d then ask\n", i, 1000*(1+r.IntN(90)), 1+r.IntN(23))
			}
		}
		b.WriteString("never tries on e when count(e by a where bad and not got stop, 1d) > 9\nnever spent on e when sum(e.x by a where not got ask, 1d) > 90000\n")
		p, err := lang.Load(b.String())
		if err != nil {
			return err
		}
		start := time.Now()
		rs, err := probe.Check(context.Background(), p, probe.Options{Solver: solver})
		if err != nil {
			return err
		}
		took, open := time.Since(start), 0
		for _, x := range rs {
			if x.Level == probe.Skipped || !x.Proven && x.Trace == nil {
				open++
			}
		}
		x, at := engine.New(p), time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
		start = time.Now()
		done := 0
		for ; time.Since(start) < 2*time.Second; done++ {
			at = at.Add(50 * time.Millisecond)
			x.Decide(&engine.Event{Type: "e", At: at, Fields: map[string]engine.Value{
				"a": {Type: lang.Text, Text: fmt.Sprint("a", r.IntN(5000))}, "b": {Type: lang.Text, Text: fmt.Sprint("b", r.IntN(5000))},
				"x": {Type: lang.Number, Num: lang.Num(r.IntN(1000)) * lang.One}, "bad": {Type: lang.Bool, Bool: r.IntN(5) == 0},
			}})
		}
		if _, err := fmt.Fprintf(w, "| %d | %s | %d, of which %d without an answer | %d |\n", n, took.Round(10*time.Millisecond), len(rs), open, int(float64(done)/time.Since(start).Seconds())/100*100); err != nil {
			return err
		}
	}
	return nil
}
