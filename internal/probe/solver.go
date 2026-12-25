// Package probe looks for sequences of events that show a mistake in a set of
// rules. It asks the Z3 solver, and replays every answer in the real engine
// before it reports anything.
package probe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ErrNoSolver means that Z3 is not installed.
var ErrNoSolver = errors.New("the solver z3 was not found; install it with \"brew install z3\" or \"apt install z3\"")

type answer struct {
	status string // sat, unsat or unknown
	nums   map[string]int64
	bools  map[string]bool
}

// solve runs one script in its own process, which ends with the context.
func solve(ctx context.Context, path, script string, names []string, limit time.Duration) (*answer, error) {
	ctx, cancel := context.WithTimeout(ctx, limit+2*time.Second)
	defer cancel()
	if len(names) > 0 {
		script += "(check-sat)\n(get-value (" + strings.Join(names, " ") + "))\n"
	} else {
		script += "(check-sat)\n"
	}
	cmd := exec.CommandContext(ctx, path, "-in", fmt.Sprintf("-t:%d", limit.Milliseconds())) // #nosec G204 -- the operator chooses the path
	cmd.Stdin = strings.NewReader(script)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, ErrNoSolver
	}
	first, rest, _ := strings.Cut(out.String(), "\n")
	a := &answer{status: strings.TrimSpace(first), nums: map[string]int64{}, bools: map[string]bool{}}
	switch a.status {
	case "unsat":
		return a, nil // get-value fails then, which is fine
	case "sat":
		return a, a.read(rest)
	case "unknown", "timeout", "":
		if a.status == "" && ctx.Err() == nil && err != nil {
			return nil, fmt.Errorf("z3: %w", err)
		}
		a.status = "unknown"
		return a, nil
	}
	if strings.Contains(first, "canceled") || strings.Contains(first, "timeout") {
		a.status = "unknown" // older versions stop in this way
		return a, nil
	}
	return nil, fmt.Errorf("z3: %s", first)
}

// read parses ((|a| 5) (|b| (- 3)) (|c| true)).
func (a *answer) read(s string) error {
	var toks []string
	for i := 0; i < len(s); {
		switch s[i] {
		case '(', ')':
			toks = append(toks, s[i:i+1])
			i++
		case ' ', '\n', '\r', '\t':
			i++
		case '|':
			j := i + 1 + strings.IndexByte(s[i+1:], '|') + 1
			toks = append(toks, s[i:j])
			i = j
		default:
			j := i
			for j < len(s) && !strings.ContainsRune("() \n\r\t", rune(s[j])) {
				j++
			}
			toks = append(toks, s[i:j])
			i = j
		}
	}
	for i := 1; i+3 < len(toks) && toks[i] == "("; {
		name, v := toks[i+1], toks[i+2]
		i += 3
		sign := int64(1)
		if v == "(" && toks[i] == "-" {
			sign, v = -1, toks[i+1]
			i += 3
		}
		i++ // the closing bracket
		if v == "true" || v == "false" {
			a.bools[name] = v == "true"
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("z3 answered %s = %s", name, v)
		}
		a.nums[name] = sign * n
	}
	return nil
}

// Old says so if the solver is a version that is known to be too slow. It
// gives right answers, but often none within the time.
func Old(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output() // #nosec G204 -- the operator chooses the path
	var major, minor int
	if _, scan := fmt.Sscanf(string(out), "Z3 version %d.%d", &major, &minor); err != nil || scan != nil || major > 4 || minor >= 13 {
		return ""
	}
	return fmt.Sprintf("Z3 %d.%d is old and slow, so some checks will run out of time; use 4.13 or newer", major, minor)
}
