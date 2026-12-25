package engine

import (
	"math"
	"math/bits"
	"slices"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// item is one event in a window.
type item struct {
	at int64 // milliseconds
	v  Value
}

// window holds what an aggregate needs about one group. Items are in order of
// time. Count and sum are kept up to date, so reading them takes no time, and
// adding an event takes constant time on average.
type window struct {
	items []item
	head  int
	have  int // items that have a value
	sum   total
	seen  map[Value]int // distinct only
	best  []item        // min and max only: candidates, the best one first
}

// total is a sum of 128 bits. It cannot overflow, and taking away what was
// added gives back exactly what was there before.
type total struct {
	hi int64
	lo uint64
}

func (t *total) add(n lang.Num) {
	lo, carry := bits.Add64(t.lo, uint64(n), 0)     // #nosec G115 -- two's complement
	t.lo, t.hi = lo, t.hi+int64(n>>63)+int64(carry) // #nosec G115 -- 0 or 1
}

func (t total) num() lang.Num {
	switch {
	case t.hi > 0 || t.hi == 0 && t.lo > math.MaxInt64:
		return math.MaxInt64
	case t.hi < -1 || t.hi == -1 && t.lo <= 1<<63:
		return -math.MaxInt64
	}
	return lang.Num(t.lo) // #nosec G115 -- two's complement
}

func (w *window) size() int { return len(w.items) - w.head }

func better(fn string, a, b lang.Num) bool {
	if fn == "min" {
		return a <= b
	}
	return a >= b
}

func (w *window) add(fn string, it item) {
	w.items = append(w.items, it)
	if it.v.Type == "" {
		return
	}
	w.have++
	switch fn {
	case "sum", "avg":
		w.sum.add(it.v.Num)
	case "distinct":
		if w.seen == nil {
			w.seen = map[Value]int{}
		}
		w.seen[it.v]++
	case "min", "max":
		for len(w.best) > 0 && better(fn, it.v.Num, w.best[len(w.best)-1].v.Num) {
			w.best = w.best[:len(w.best)-1]
		}
		w.best = append(w.best, it)
	}
}

// drop removes what happened at or before the given time.
func (w *window) drop(fn string, until int64) {
	for w.head < len(w.items) && w.items[w.head].at <= until {
		it := w.items[w.head]
		w.items[w.head] = item{}
		w.head++
		if it.v.Type == "" {
			continue
		}
		w.have--
		switch fn {
		case "sum", "avg":
			w.sum.add(-it.v.Num)
		case "distinct":
			if w.seen[it.v]--; w.seen[it.v] == 0 {
				delete(w.seen, it.v)
			}
		}
	}
	for len(w.best) > 0 && w.best[0].at <= until {
		w.best = w.best[1:]
	}
	if w.head > 32 && w.head > len(w.items)/2 {
		w.items, w.head = slices.Clone(w.items[w.head:]), 0
	}
}

// value reads the aggregate as if extra had been added.
func (w *window) value(fn string, extra *item) Value {
	n, have, sum := w.size(), w.have, w.sum
	valued := extra != nil && extra.v.Type != ""
	if extra != nil {
		n++
	}
	if valued {
		have++
	}
	out := Value{Type: lang.Number}
	switch fn {
	case "count":
		out.Num = lang.Num(n) * lang.One
	case "sum", "avg":
		if valued {
			sum.add(extra.v.Num)
		}
		if out.Num = sum.num(); fn == "avg" {
			if have == 0 {
				return Value{}
			}
			out.Num = floorDiv(out.Num, lang.Num(have))
		}
	case "distinct":
		d := len(w.seen)
		if valued && w.seen[extra.v] == 0 {
			d++
		}
		out.Num = lang.Num(d) * lang.One
	default:
		if have == 0 {
			return Value{}
		}
		if len(w.best) > 0 {
			out.Num = w.best[0].v.Num
		}
		if valued && (len(w.best) == 0 || better(fn, extra.v.Num, out.Num)) {
			out.Num = extra.v.Num
		}
	}
	return out
}

func floorDiv(a, b lang.Num) lang.Num {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
