// Package engine evaluates rules on a stream of events.
package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/b2pacific/rulebreaker/internal/lang"
)

// Value is a field of an event. The zero value is missing.
type Value struct {
	Type lang.Type
	Num  lang.Num
	Text string
	Bool bool
}

// MarshalJSON writes the plain value.
func (v Value) MarshalJSON() ([]byte, error) { return json.Marshal(v.any()) }

// UnmarshalJSON reads a plain value.
func (v *Value) UnmarshalJSON(b []byte) error {
	*v = Value{}
	switch {
	case len(b) == 0 || string(b) == "null":
		return nil
	case b[0] == '"':
		v.Type = lang.Text
		return json.Unmarshal(b, &v.Text)
	case b[0] == 't' || b[0] == 'f':
		v.Type = lang.Bool
		return json.Unmarshal(b, &v.Bool)
	}
	v.Type = lang.Number
	return json.Unmarshal(b, &v.Num)
}

func (v Value) any() any {
	switch v.Type {
	case lang.Number:
		return v.Num
	case lang.Text:
		return v.Text
	case lang.Bool:
		return v.Bool
	}
	return nil
}

func (v Value) String() string {
	b, _ := json.Marshal(v)
	return string(b)
}

// Event is an input. Its fields have been checked against the program.
type Event struct {
	ID     string           `json:"id,omitempty"` // chosen by the sender, to send again safely
	Type   string           `json:"type"`
	At     time.Time        `json:"at"`
	Fields map[string]Value `json:"fields"`
}

// ErrEvent means that an event does not fit its description.
var ErrEvent = errors.New("the event does not fit")

// Decode reads an event such as {"type":"login","at":"2026-01-02T15:04:05Z",
// "fields":{"user":"ann"}}. Without a time it happened now.
func Decode(p *lang.Program, data []byte, now time.Time) (*Event, error) {
	var raw struct {
		ID     string                     `json:"id"`
		Type   string                     `json:"type"`
		At     *time.Time                 `json:"at"`
		Fields map[string]json.RawMessage `json:"fields"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&raw); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEvent, err)
	}
	def := p.Events[raw.Type]
	if def == nil {
		return nil, fmt.Errorf("%w: there is no event %q", ErrEvent, raw.Type)
	}
	if len(raw.ID) > 200 {
		return nil, fmt.Errorf("%w: the id is longer than 200 bytes", ErrEvent)
	}
	if err := storable(raw.ID); err != nil {
		return nil, fmt.Errorf("%w: id: %w", ErrEvent, err)
	}
	e := &Event{ID: raw.ID, Type: raw.Type, At: now, Fields: make(map[string]Value, len(def.Fields))}
	if raw.At != nil {
		e.At = *raw.At
	}
	if ms := e.At.UnixMilli(); ms < 0 || ms > math.MaxInt64/4 || e.At.Year() > 9000 {
		return nil, fmt.Errorf("%w: the time %s is out of range", ErrEvent, e.At)
	}
	e.At = e.At.UTC().Truncate(time.Millisecond)
	for _, f := range def.Fields {
		b, ok := raw.Fields[f.Name]
		delete(raw.Fields, f.Name)
		if !ok || string(b) == "null" {
			if !f.Optional {
				return nil, fmt.Errorf("%w: %s is missing", ErrEvent, f.Name)
			}
			continue
		}
		v := Value{Type: f.Type}
		var err error
		switch f.Type {
		case lang.Number:
			if err = json.Unmarshal(b, &v.Num); err == nil {
				err = inRange(f, v.Num)
			}
		case lang.Text:
			if err = json.Unmarshal(b, &v.Text); err == nil {
				err = storable(v.Text)
			}
		case lang.Bool:
			err = json.Unmarshal(b, &v.Bool)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrEvent, f.Name, err)
		}
		e.Fields[f.Name] = v
	}
	if len(raw.Fields) > 0 {
		var extra []string
		for k := range raw.Fields {
			extra = append(extra, k)
		}
		slices.Sort(extra)
		return nil, fmt.Errorf("%w: %s has no field %s", ErrEvent, raw.Type, strings.Join(extra, ", "))
	}
	return e, nil
}

// storable refuses the one character that Postgres cannot keep in a text.
func storable(s string) error {
	if strings.ContainsRune(s, 0) {
		return errors.New("a text cannot hold the character \\u0000")
	}
	return nil
}

func inRange(f *lang.Field, n lang.Num) error {
	if lo, hi := f.Range(); n < lo || n > hi {
		return fmt.Errorf("%s is not within %s..%s", n, lo, hi)
	}
	if f.Whole && n%lang.One != 0 {
		return fmt.Errorf("%s is not a whole number", n)
	}
	return nil
}
