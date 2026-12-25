package service

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// Suggest describes an event by looking at samples of it.
func Suggest(name string, samples []map[string]any) string {
	type seen struct {
		*lang.Field
		n      int
		lo, hi float64
		whole  bool
	}
	fields, left := map[string]*seen{}, map[string]string{}
	for _, s := range samples {
		for k, v := range s {
			var t lang.Type
			n := 0.0
			switch x := v.(type) {
			case nil:
				continue
			case bool:
				t = lang.Bool
			case string:
				t = lang.Text
			case float64:
				t, n = lang.Number, x
			default:
				left[k] = "it is not a number, a text or true/false"
				continue
			}
			if !lang.IsName(k) {
				left[k] = "its name has other signs than letters, digits and _, or is a word of the language"
				continue
			}
			f := fields[k]
			if f == nil {
				f = &seen{Field: &lang.Field{Name: k, Type: t}, whole: true}
				fields[k] = f
			}
			if f.Type != t {
				left[k] = "it is not always of the same type"
			}
			f.lo, f.hi, f.whole = min(f.lo, n), max(f.hi, n), f.whole && n == math.Trunc(n)
			f.n++
		}
	}
	e := &lang.Event{Name: name}
	for k, f := range fields {
		if left[k] != "" {
			continue
		}
		f.Optional = f.n < len(samples)
		if f.Type == lang.Number {
			f.Whole = f.whole
			// Leave room: up to a hundred times what was seen, as a round number.
			limit := math.Pow(10, math.Ceil(math.Log10(max(1, f.hi, -f.lo)))+1)
			hi := min(lang.Largest, lang.Num(min(limit, 1e12))*lang.One)
			lo := lang.Num(0)
			if f.lo < 0 {
				lo = -hi
			}
			f.Min, f.Max = &lo, &hi
		}
		e.Fields = append(e.Fields, f.Field)
	}
	slices.SortFunc(e.Fields, func(a, b *lang.Field) int { return strings.Compare(a.Name, b.Name) })
	var notes []string
	for k, why := range left {
		notes = append(notes, fmt.Sprintf("# %q was left out: %s.\n", k, why))
	}
	slices.Sort(notes)
	return strings.Join(notes, "") + e.String()
}
