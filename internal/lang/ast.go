// Package lang is the rule language: parsing, checking and printing.
package lang

import "time"

// Type is the type of a value.
type Type string

// The types of the language.
const (
	Number Type = "number"
	Text   Type = "text"
	Bool   Type = "bool"
)

// File is a parsed source text.
type File struct {
	Events   []*Event   `json:"events"`
	Outcomes []*Outcome `json:"outcomes"`
	Lists    []*List    `json:"lists"`
	Rules    []*Rule    `json:"rules"`
	Tables   []*Table   `json:"tables"`
	Promises []*Promise `json:"promises"`
}

// Span is where a declaration stands in the source, in bytes. An editor can
// replace one declaration and leave the rest, comments included, alone.
type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Field is a named value of an event or an outcome.
type Field struct {
	Name     string `json:"name"`
	Type     Type   `json:"type"`
	Min      *Num   `json:"min,omitempty"`
	Max      *Num   `json:"max,omitempty"`
	Whole    bool   `json:"whole,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

// Range is the values that a number field accepts.
func (f *Field) Range() (lo, hi Num) {
	lo, hi = -Usual, Usual
	if f.Min != nil {
		lo, hi = *f.Min, *f.Max
	}
	return lo, hi
}

// Event describes one kind of input.
type Event struct {
	Name   string   `json:"name"`
	Fields []*Field `json:"fields"`
	Span   Span     `json:"span"`
}

// Outcome is something that a rule can decide. Those declared first are the
// strongest.
type Outcome struct {
	Name     string   `json:"name"`
	Fields   []*Field `json:"fields,omitempty"`
	Excludes []string `json:"excludes,omitempty"`
	Note     string   `json:"note,omitempty"`
	Span     Span     `json:"span"`
}

// List is a named set of texts or numbers.
type List struct {
	Name  string  `json:"name"`
	Items []*Expr `json:"items"`
	Span  Span    `json:"span"`
}

// Rule decides an outcome when its condition holds for an event.
type Rule struct {
	Name string  `json:"name"`
	On   string  `json:"on"`
	Note string  `json:"note,omitempty"`
	When *Expr   `json:"when"`
	Then *Action `json:"then"`
	Span Span    `json:"span"`

	// Table and Row are set for rules that were made from a table. Only the
	// first matching row of a table counts.
	Table string `json:"table,omitempty"`
	Row   int    `json:"row,omitempty"`
}

// Action is an outcome with its values.
type Action struct {
	Outcome string  `json:"outcome"`
	Args    []*Expr `json:"args,omitempty"`
	pos     int
}

// Table is a set of similar rules. The first row that matches decides.
type Table struct {
	Name    string  `json:"name"`
	On      string  `json:"on"`
	Note    string  `json:"note,omitempty"`
	Inputs  []*Expr `json:"inputs"`
	Outcome string  `json:"outcome"`
	Rows    []*Row  `json:"rows"`
	Span    Span    `json:"span"`
	pos     int
}

// Row is one line of a table.
type Row struct {
	Cells []*Cell `json:"cells"`
	Args  []*Expr `json:"args,omitempty"`
	pos   int
}

// Cell tests one input. Op is a comparison, "in", "between" or "any".
type Cell struct {
	Op   string  `json:"op"`
	Args []*Expr `json:"args,omitempty"`
}

// Promise is a statement about all possible sequences of events. "never" says
// that the condition must not occur. "most" asks how large a value can get.
type Promise struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	On   string `json:"on"`
	Note string `json:"note,omitempty"`
	Expr *Expr  `json:"expr"`
	Span Span   `json:"span"`
}

// Expr is an expression. Op says which other fields are used:
// num, text, bool, field, list (named), items, agg, got, call,
// not, neg, and, or, in, = != < <= > >=, + - * /.
type Expr struct {
	Op   string  `json:"op"`
	Num  Num     `json:"num,omitempty"`
	Text string  `json:"text,omitempty"` // text value, or the name of a field, list, outcome or function
	Bool bool    `json:"bool,omitempty"`
	Args []*Expr `json:"args,omitempty"`
	Agg  *Agg    `json:"agg,omitempty"`

	pos  int
	Type Type `json:"-"` // set by Check
}

// Agg summarises the events of a stream that lie within a window before now,
// the current event included.
type Agg struct {
	Fn     string   `json:"fn"`     // count, sum, avg, min, max, distinct
	Stream string   `json:"stream"` // an event, or an outcome for the events that got it
	Field  string   `json:"field,omitempty"`
	By     []string `json:"by,omitempty"`
	Where  *Expr    `json:"where,omitempty"`
	Window Window   `json:"window"`
}

// Window is a length of time in seconds.
type Window int64

// Duration converts to the standard type.
func (w Window) Duration() time.Duration { return time.Duration(w) * time.Second }

// Walk visits e and everything below it, except conditions inside aggregates.
func (e *Expr) Walk(f func(*Expr)) {
	if e == nil {
		return
	}
	f(e)
	for _, a := range e.Args {
		a.Walk(f)
	}
}
