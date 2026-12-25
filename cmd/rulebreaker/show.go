package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/b2pacific/rulebreaker/internal/engine"
)

func sorted(m map[string]engine.Value) []string { return slices.Sorted(maps.Keys(m)) }

func given(gs []engine.Given) string {
	if len(gs) == 0 {
		return "nothing"
	}
	var out []string
	for _, g := range gs {
		s := g.Outcome
		if len(g.Values) > 0 {
			var vs []string
			for _, v := range g.Values {
				vs = append(vs, v.String())
			}
			s += "(" + strings.Join(vs, ", ") + ")"
		}
		out = append(out, s)
	}
	return strings.Join(out, ", ")
}
