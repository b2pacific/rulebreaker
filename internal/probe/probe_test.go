package probe

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

func options(t testing.TB) Options {
	o := Options{Solver: os.Getenv("Z3"), Budget: 10 * time.Second}
	if err := Available(o.Solver); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	return o
}

func load(t testing.TB, src string) *lang.Program {
	t.Helper()
	p, err := lang.Load(src)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func show(rs []Result) string {
	var b strings.Builder
	for _, r := range rs {
		b.WriteString("  " + string(r.Level) + " " + r.Check + " " + r.Name + ": " + r.Message + " (" + r.Took + ")\n")
		if r.Level == Problem || r.Check == "change" {
			for _, s := range r.Trace {
				b.WriteString("      " + s.Event.At.Format("Mon 15:04:05 ") + s.Event.Type)
				for k, v := range s.Event.Fields {
					b.WriteString(" " + k + "=" + v.String())
				}
				for _, g := range s.Decision.Given {
					b.WriteString(" -> " + g.Outcome)
				}
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

const domain = `event login { user text
 country text
 success bool }
event pay { user text
 amount number 0..100000 }
outcome lock
outcome review
outcome allow excludes lock, review
`

func TestCheck(t *testing.T) {
	o := options(t)
	for name, c := range map[string]struct {
		src  string
		want []string // "level check name: start of message"
	}{
		"a limit per user holds": {
			`rule lockout on login when count(login by user where not success, 10m) >= 5 then lock
never guess on login when count(login by user where not success and not got lock, 10m) > 5`,
			[]string{"ok promise guess: This promise always holds"},
		},
		"a longer window is not covered": {
			`rule lockout on login when count(login by user where not success, 10m) >= 5 then lock
never guess on login when count(login by user where not success and not got lock, 1h) > 5`,
			[]string{"problem promise guess: This promise can be broken with 6 events"},
		},
		"a small payment first": {
			`rule big on pay when sum(pay.amount by user, 1h) > 50000 and count(pay by user, 1h) = 1 then review
never large on pay when sum(pay.amount by user where not got review, 1h) > 50000`,
			[]string{"problem promise large: This promise can be broken with 2 events"},
		},
		"dead and idle rules": {
			`rule a on pay when amount > 500 then review
rule b on pay when amount > 1000 then review
rule c on pay when count(pay by user, 1h) > 5 and count(pay by user, 1d) < 3 then review
rule d on pay when amount < 0 then lock`,
			[]string{"warning rule b: This rule never changes", "warning rule c: This rule can never apply", "warning rule d: This rule can never apply", "ok rule a"},
		},
		"outcomes that exclude each other": {
			`rule a on pay when amount > 500 then review
rule b on pay when count(pay by user, 1h) < 3 then allow
rule c on login when success then lock`,
			[]string{"info conflict review and allow: Rules can disagree", "ok conflict lock and allow: No event can get both"},
		},
		"a cap": {
			`rule cap on pay when sum(pay.amount by user, 1d) > 1000 then review
most hour on pay of sum(pay.amount by user where not got review, 1h)
most all on pay of sum(pay.amount where not got review, 1h)`,
			[]string{"info most hour: The most is 1000. Nothing can go beyond", "warning most all: It keeps growing"},
		},
		"two values of different size": {
			`rule a on pay when amount > 99999 then lock
most amount on pay of amount + 100
most times on pay of count(pay by user, 1d)`,
			[]string{"info most amount: The most is 100100", "warning most times: It keeps growing"},
		},
		"refunds leave the window too": { // so a sum can grow without an event
			`event move { user text
 amount number -100..100 }
rule cap on move when sum(move.amount by user where not got review, 10s) > 100 then review
never over on move when sum(move.amount by user where not got review, 10s) > 100`,
			[]string{"problem promise over: This promise can be broken with"},
		},
		"a table with a hole": {
			`table t on pay when amount then review
 | < 10 |
 | 20..30 |
table full on pay when amount then review
 | < 10 |
 | >= 10 |`,
			[]string{"info gap t: Some cases", "ok gap full: The rows cover"},
		},
		"what the solver cannot do": {
			`rule a on pay when amount * amount > 500 then review`, []string{"skipped rule a: Not checked: it multiplies"},
		},
		"time of day and texts": {
			`list bad = ["XX"]
rule night on login when hour() < 6 and weekday() = 7 and country in bad then review
never quiet on login when count(login by country where contains(user, "admin") and not got review, 1h) > 1`,
			[]string{"problem promise quiet: This promise can be broken with 2 events", "ok rule night"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rs, err := Check(t.Context(), load(t, domain+c.src), o)
			if err != nil {
				t.Fatal(err)
			}
			text := show(rs)
			t.Log("\n" + text)
			for _, w := range c.want {
				if !strings.Contains(text, "  "+w) {
					t.Errorf("missing: %s", w)
				}
			}
			if strings.Contains(text, "disagree about") {
				t.Error("the solver and the engine disagree")
			}
		})
	}
}

func TestCompare(t *testing.T) {
	o := options(t)
	o.Events = 8
	base := domain + `rule a on pay when sum(pay.amount by user, 1d) > 1000 then review`
	noted := strings.Replace(base, "amount number 0..100000", "amount number 0..100000\n note text optional", 1)
	for next, want := range map[string]string{
		domain + `rule b on pay when not (sum(pay.amount by user, 1d) <= 1000) then review`:                             "ok change all outcomes: Both versions decide the same",
		domain + `rule a on pay when sum(pay.amount by user, 1h) > 1000 then review`:                                    "info change review: Some events get review only with the old",
		domain + `rule a on pay when sum(pay.amount by user, 1d) > 900 then review`:                                     "info change review: Some events get review only with the new",
		domain + "rule a on pay when sum(pay.amount by user, 1d) > 1000 then review\nrule l on pay when true then lock": "info change lock: Some events get lock only with the new",
		strings.Replace(noted, "> 1000", "> 5", 1):                                                                      "warning change pay: Not compared: the event pay is described differently",
		noted:                                    "ok change all outcomes: No other event was found",
		base + "\nevent extra { n number 0..9 }": "warning change extra: Not compared: the event extra is new",
		"event pay" + strings.SplitN(base, "event pay", 2)[1]: "warning change login: Not compared: the event login is gone",
	} {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			rs, err := Compare(t.Context(), load(t, base), load(t, next), o)
			if err != nil || !strings.Contains(show(rs), want) {
				t.Errorf("%v, want %s\n%s", err, want, show(rs))
			}
		})
	}
}

func TestCompareWithoutCommonEvents(t *testing.T) {
	src := "event a { n number 0..9 }\noutcome o\nrule r on a when n > 5 then o"
	rs, err := Compare(t.Context(), load(t, src), load(t, strings.Replace(src, "0..9", "0..8", 1)), options(t))
	if err != nil || len(rs) != 1 || rs[0].Level != Warning {
		t.Errorf("nothing was compared, so nothing is fine: %v\n%s", err, show(rs))
	}
}

func TestStops(t *testing.T) {
	o := options(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Check(ctx, load(t, domain+`rule a on pay when amount > 5 then review`), o); err == nil {
		t.Error("a cancelled check must say so")
	}
}
