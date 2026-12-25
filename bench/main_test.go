package main

import (
	"os"
	"strings"
	"testing"

	"github.com/b2pacific/rulebreaker/internal/probe"
)

func TestNoWrongAnswers(t *testing.T) {
	solver := os.Getenv("Z3")
	if solver == "" {
		solver = "z3"
	}
	if err := probe.Available(solver); err != nil {
		t.Skip(err)
	}
	var b strings.Builder
	if err := run(&b, solver, 90, 2, 25, 0); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "wrong or missing") {
		t.Error(b.String())
	}
}
