// Package assist writes rules from plain English with a language model. What
// it returns is only a proposal: it has been read by the parser and tried by
// the solver, and a person has to save and approve it.
package assist

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/b2pacific/rulebreaker/docs"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/probe"
)

// Model answers in a conversation. Roles alternate, and the user begins.
type Model interface {
	Name() string
	Answer(ctx context.Context, system string, turns []string) (string, error)
}

// ErrAnswer means that the model gave nothing usable.
var ErrAnswer = errors.New("the model gave no usable answer")

// Proposal is what a model suggests.
type Proposal struct {
	Source    string         `json:"source"`    // the whole new text
	Changed   []string       `json:"changed"`   // names of declarations that are new, different or gone
	Says      string         `json:"says"`      // the explanation of the model
	Broken    []probe.Result `json:"broken"`    // promises that it still breaks
	Unchecked []probe.Result `json:"unchecked"` // promises that the solver cannot check
	Promises  []string       `json:"promises"`  // promises that it changes or removes
	Checked   bool           `json:"checked"`   // false without a solver
	Rounds    int            `json:"rounds"`
}

const system = `You write rules in a small language. A program checks your rules, and a person reads and approves them.

%s

# How to answer

First explain in at most four short sentences what you change and why, in plain words for someone who does not write code. Then give the changes in one block:

` + "```rules" + `
the complete text of each declaration that is new or different
` + "```" + `

- A declaration with a name that exists replaces the old one. Leave out what stays the same.
- To remove a declaration, write a line "# remove: name" in the block.
- Use only events and fields that exist, unless you are asked to add some.
- Never change, weaken or remove a promise (never, most) unless you are asked to change that promise. If rules break a promise, change the rules.
- Prefer the smallest change. Give new rules a short note in quotes.
- If the request is unclear, choose the most cautious reading and say so.`

// Helper asks a model and checks its answers.
type Helper struct {
	Model Model
	Probe probe.Options
	Tries int
	// Lock refuses answers that change or remove a promise. Otherwise a model
	// that is asked to keep a promise can "succeed" by deleting it.
	Lock bool
}

// Propose changes a rule text as asked.
func (h *Helper) Propose(ctx context.Context, source, request string) (*Proposal, error) {
	turns := []string{fmt.Sprintf("These are the rules now:\n\n```rules\n%s\n```\n\nThe request:\n%s", source, request)}
	var best *Proposal
	why := ""
	for round := range max(1, h.Tries) {
		text, err := h.Model.Answer(ctx, fmt.Sprintf(system, docs.Language), turns)
		if err != nil {
			if best != nil && ctx.Err() == nil {
				break
			}
			return nil, err
		}
		turns = append(turns, text)
		says, block, ok := split(text)
		if !ok {
			why = "there is no block that starts with ```rules"
			turns = append(turns, "I found no block that starts with ```rules. Please answer again as described.")
			continue
		}
		next, changed, err := Merge(source, block)
		var p *lang.Program
		var touched []string
		if err == nil {
			touched = promises(source, next)
			if h.Lock && len(touched) > 0 {
				err = fmt.Errorf("you must not change or remove the promise %s; change the rules instead", strings.Join(touched, ", "))
			}
		}
		if err == nil {
			p, err = lang.Load(next)
		}
		if err != nil {
			why = err.Error()
			turns = append(turns, "This does not work. The lines are those of the whole text:\n\n"+err.Error()+"\n\nPlease give the whole block again, corrected.")
			continue
		}
		now := &Proposal{Source: next, Changed: changed, Says: says, Promises: touched, Broken: []probe.Result{}, Unchecked: []probe.Result{}, Rounds: round + 1}
		// The solver looks only at the promises here. The rest is shown later.
		rs, err := probe.Promises(ctx, p, h.Probe)
		if err == nil {
			now.Checked = true
			for _, r := range rs {
				if r.Level == probe.Problem {
					now.Broken = append(now.Broken, r)
				} else if r.Unchecked() {
					now.Unchecked = append(now.Unchecked, r)
				}
			}
		} else if !errors.Is(err, probe.ErrNoSolver) {
			return nil, err
		}
		if best == nil || len(now.Broken) < len(best.Broken) {
			best = now
		}
		if len(now.Broken) == 0 {
			break
		}
		turns = append(turns, "The rules can be read, but the check still finds a way to break a promise:\n\n"+Tell(now.Broken)+"\nIf the request can be met without this, please give the whole block again, improved. If not, give the same block and say why.")
	}
	if best == nil {
		return nil, fmt.Errorf("%w: %s", ErrAnswer, why)
	}
	return best, nil
}

// promises names those of the old text that the new one does not have as they
// were.
func promises(before, after string) []string {
	out := []string{}
	a, _ := lang.Parse(before)
	b, _ := lang.Parse(after)
	for _, p := range a.Promises {
		if !slices.ContainsFunc(b.Promises, func(q *lang.Promise) bool { return p.String() == q.String() }) {
			out = append(out, p.Name)
		}
	}
	return out
}

// Tell describes broken promises for a model.
func Tell(rs []probe.Result) string {
	var b strings.Builder
	for _, r := range rs {
		fmt.Fprintf(&b, "%s: %s\n", r.Name, r.Message)
		for _, s := range r.Trace {
			fmt.Fprintf(&b, "  %s %s", s.Event.At.Format("Mon 15:04:05"), s.Event.Type)
			var fs []string
			for k, v := range s.Event.Fields {
				fs = append(fs, " "+k+"="+v.String())
			}
			slices.Sort(fs)
			b.WriteString(strings.Join(fs, "") + " -> ")
			if len(s.Decision.Given) == 0 {
				b.WriteString("nothing")
			}
			for i, g := range s.Decision.Given {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(g.Outcome)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

var blockStart = regexp.MustCompile("(?m)^```[ \t]*(rules|text|)[ \t]*$")

func split(text string) (says, block string, ok bool) {
	at := blockStart.FindStringIndex(text)
	if at == nil {
		return "", "", false
	}
	says, block = strings.TrimSpace(text[:at[0]]), text[at[1]:]
	end := strings.Index(block, "\n```")
	if end < 0 {
		return "", "", false
	}
	return says, strings.Trim(block[:end], "\n"), true
}

var removal = regexp.MustCompile(`(?m)^[ \t]*#[ \t]*remove:[ \t]*([A-Za-z_][A-Za-z0-9_]*)[ \t]*$`)

// Merge puts the declarations of a change into a source text. The rest of the
// text, with its comments, stays as it is.
func Merge(source, change string) (string, []string, error) {
	f, err := lang.Parse(source)
	if err != nil {
		return "", nil, fmt.Errorf("the present rules have mistakes: %w", err)
	}
	c, err := lang.Parse(change)
	if err != nil {
		return "", nil, fmt.Errorf("in your block: %w", err)
	}
	texts, added := map[string]string{}, []string{}
	for _, p := range c.Declarations() {
		if _, twice := texts[p.Name]; twice {
			return "", nil, fmt.Errorf("your block declares %s twice", p.Name)
		}
		texts[p.Name] = change[p.Start:p.End]
		added = append(added, p.Name)
	}
	kinds := map[string]string{}
	for _, d := range f.Declarations() {
		kinds[d.Name] = fmt.Sprintf("%T", d.Stringer)
	}
	for _, d := range c.Declarations() {
		if k := kinds[d.Name]; k != "" && k != fmt.Sprintf("%T", d.Stringer) {
			return "", nil, fmt.Errorf("%s exists already as something else; choose another name", d.Name)
		}
	}
	gone := map[string]bool{}
	for _, m := range removal.FindAllStringSubmatch(change, -1) {
		if _, ok := texts[m[1]]; !ok {
			gone[m[1]] = true
		}
	}
	var b strings.Builder
	changed, at := []string{}, 0
	for _, p := range f.Declarations() {
		b.WriteString(source[at:p.Start])
		at = p.End
		text, ok := texts[p.Name]
		switch {
		case gone[p.Name]:
			changed = append(changed, p.Name)
			at += len(source[at:]) - len(strings.TrimLeft(source[at:], "\n"))
			continue
		case !ok:
			text = source[p.Start:p.End]
		case text != source[p.Start:p.End]:
			changed = append(changed, p.Name)
		}
		delete(texts, p.Name)
		b.WriteString(text)
	}
	b.WriteString(strings.TrimRight(source[at:], "\n"))
	for _, name := range added {
		if text, ok := texts[name]; ok {
			changed = append(changed, name)
			b.WriteString("\n\n" + text)
		}
	}
	return strings.TrimLeft(b.String(), "\n") + "\n", changed, nil
}

// limit is how long a model may take for one answer.
const limit = 3 * time.Minute
