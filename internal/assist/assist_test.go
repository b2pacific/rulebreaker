package assist

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/docs"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/probe"
)

const source = `# Top.
event pay { user text
 amount number 0..1000 }
outcome block

# About big.
rule big on pay when amount > 500 then block
rule old on pay when amount > 900 then block

never much on pay when sum(pay.amount by user where not got block, 1h) > 600
# End.
`

type script struct {
	answers []string
	turns   [][]string
}

func (*script) Name() string { return "script" }

func (s *script) Answer(_ context.Context, system string, turns []string) (string, error) {
	if !strings.Contains(system, "# The rule language") {
		return "", errors.New("no guide")
	}
	s.turns = append(s.turns, turns)
	if len(s.turns) > len(s.answers) {
		return "", errors.New("no more answers")
	}
	return s.answers[len(s.turns)-1], nil
}

func TestMerge(t *testing.T) {
	got, changed, err := Merge(source, "rule big on pay when amount > 400 then block\n# remove: old\noutcome warn\nrule w on pay when amount > 9 then warn")
	want := `# Top.
event pay { user text
 amount number 0..1000 }
outcome block

# About big.
rule big on pay when amount > 400 then block
never much on pay when sum(pay.amount by user where not got block, 1h) > 600
# End.

outcome warn

rule w on pay when amount > 9 then warn
`
	if err != nil || got != want || strings.Join(changed, " ") != "big old warn w" {
		t.Errorf("%v %v\n%s", err, changed, got)
	}
	if same, changed, err := Merge(source, "outcome block"); err != nil || same != source || len(changed) != 0 {
		t.Errorf("%v %v\n%s", err, changed, same)
	}
}

func TestPropose(t *testing.T) {
	o := probe.Options{Solver: os.Getenv("Z3"), Budget: 10 * time.Second}
	block := func(s string) string { return "I limit the sum.\n\n```rules\n" + s + "\n```\n" }
	m := &script{answers: []string{
		"Sure!",
		block("rule cap on pay when sum(pay.amout by user, 1h) > 600 then block"),
		block("rule cap on pay when sum(pay.amount by user, 1h) > 700 then block"),
		block("rule cap on pay when sum(pay.amount by user where not got block, 1h) > 600 then block"),
	}}
	h := &Helper{Model: m, Probe: o, Tries: 4}
	p, err := h.Propose(t.Context(), source, "limit each user to 600 an hour")
	if err != nil {
		t.Fatal(err)
	}
	if probe.Available(o.Solver) != nil {
		if p.Checked || p.Rounds != 3 {
			t.Fatalf("%+v", p)
		}
		t.Skip("no solver")
	}
	if !p.Checked || p.Rounds != 4 || len(p.Broken) != 0 || p.Says != "I limit the sum." || !strings.Contains(p.Source, "# About big.") {
		t.Errorf("%+v", p)
	}
	last := m.turns[3]
	if !strings.Contains(last[2], "no block") || !strings.Contains(last[4], "did you mean amount") || !strings.Contains(last[6], "-> nothing") {
		t.Errorf("%q", last)
	}

	// If a promise stays broken, the best answer is returned and says so.
	h.Model, h.Tries = &script{answers: m.answers[2:3]}, 2
	if p, err = h.Propose(t.Context(), source, "x"); err != nil || len(p.Broken) != 1 {
		t.Errorf("%+v, %v", p, err)
	}
	// A promise that the solver cannot check is named, as it may be broken.
	h.Model, h.Tries = &script{answers: []string{block("never square on pay when amount * amount > 9")}}, 1
	if p, err = h.Propose(t.Context(), source, "x"); err != nil || len(p.Unchecked) != 1 || p.Unchecked[0].Name != "square" {
		t.Errorf("%+v, %v", p, err)
	}
	h.Model, h.Tries = &script{answers: []string{"no", "no"}}, 2
	if _, err = h.Propose(t.Context(), source, "x"); !errors.Is(err, ErrAnswer) {
		t.Errorf("%v", err)
	}
}

// The examples in the guide must be right, as models copy them.
func TestGuide(t *testing.T) {
	parts := strings.Split(docs.Language, "```")
	if len(parts) != 5 {
		t.Fatalf("%d parts", len(parts))
	}
	if _, err := lang.Load(parts[1]); err != nil {
		t.Error(err)
	}
	if _, err := lang.Load("event order { total number\n country text }\noutcome discount(percent number 0..50)\n" + parts[3]); err != nil {
		t.Error(err)
	}
}

func TestPromisesAreGuarded(t *testing.T) {
	block := func(s string) string { return "x\n```rules\n" + s + "\n```" }
	weaker := block("never much on pay when sum(pay.amount by user where not got block, 1h) > 9000")
	h := &Helper{Model: &script{answers: []string{block("rule much on pay when amount > 1 then block"), block("# remove: much"), weaker}}, Tries: 3, Lock: true}
	if _, err := h.Propose(t.Context(), source, "keep it"); !errors.Is(err, ErrAnswer) || !strings.Contains(err.Error(), "promise much") {
		t.Errorf("%v", err)
	}
	last := h.Model.(*script).turns[2] //nolint:errcheck // set above
	if !strings.Contains(last[2], "much exists already as something else") || !strings.Contains(last[4], "must not change or remove the promise much") {
		t.Errorf("%q", last)
	}
	// Without the lock the change is possible, but it is named.
	h = &Helper{Model: &script{answers: []string{weaker}}, Probe: probe.Options{Solver: "no-such-solver"}, Tries: 1}
	if p, err := h.Propose(t.Context(), source, "allow more"); err != nil || strings.Join(p.Promises, "") != "much" {
		t.Errorf("%+v, %v", p, err)
	}
}
