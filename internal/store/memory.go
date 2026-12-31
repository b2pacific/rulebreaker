package store

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// Memory keeps everything until the program ends.
type Memory struct {
	mu       sync.RWMutex
	projects map[string]*space
	messages []*waiting
	seq      int64
	next     int64
}

type space struct {
	Project
	versions []Version
	events   []Event
	ids      map[string]int
	log      []Entry
}

type waiting struct {
	Message
	due time.Time
}

// NewMemory returns an empty store.
func NewMemory() *Memory { return &Memory{projects: map[string]*space{}} }

// Close does nothing.
func (*Memory) Close() {}

func (m *Memory) read(id string, f func(*space) error) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if s := m.projects[id]; s != nil {
		return f(s)
	}
	return ErrNotFound
}

func (m *Memory) write(id string, f func(*space) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.projects[id]; s != nil {
		return f(s)
	}
	return ErrNotFound
}

// CreateProject implements Store.
func (m *Memory) CreateProject(_ context.Context, p Project) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.projects[p.ID] != nil {
		return ErrExists
	}
	m.projects[p.ID] = &space{Project: p, ids: map[string]int{}}
	return nil
}

// Projects implements Store.
func (m *Memory) Projects(context.Context) ([]Project, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := []Project{}
	for _, s := range m.projects {
		out = append(out, s.Project)
	}
	slices.SortFunc(out, func(a, b Project) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return cmpText(a.ID, b.ID)
	})
	return out, nil
}

func cmpText(a, b string) int {
	if a < b {
		return -1
	}
	return 1
}

// Project implements Store.
func (m *Memory) Project(_ context.Context, id string) (p Project, err error) {
	err = m.read(id, func(s *space) error { p = s.Project; return nil })
	return p, err
}

// UpdateProject implements Store.
func (m *Memory) UpdateProject(_ context.Context, p Project, e Entry) error {
	return m.write(p.ID, func(s *space) error {
		s.Live, s.Silent, s.Webhook, s.Secret = p.Live, p.Silent, p.Webhook, p.Secret
		s.log = append(s.log, e)
		return nil
	})
}

// AddVersion implements Store.
func (m *Memory) AddVersion(_ context.Context, project string, v Version) (Version, error) {
	err := m.write(project, func(s *space) error {
		v.Number = len(s.versions) + 1
		s.versions = append(s.versions, v)
		return nil
	})
	return v, err
}

// Versions implements Store.
func (m *Memory) Versions(_ context.Context, project string) (out []Version, err error) {
	err = m.read(project, func(s *space) error {
		out = append([]Version{}, s.versions...)
		slices.Reverse(out)
		return nil
	})
	return out, err
}

// Version implements Store.
func (m *Memory) Version(_ context.Context, project string, number int) (v Version, err error) {
	err = m.read(project, func(s *space) error {
		if number < 1 || number > len(s.versions) {
			return ErrNotFound
		}
		v = s.versions[number-1]
		return nil
	})
	return v, err
}

// Approve implements Store.
func (m *Memory) Approve(_ context.Context, project string, number int, by string, at time.Time) error {
	return m.write(project, func(s *space) error {
		if number < 1 || number > len(s.versions) {
			return ErrNotFound
		}
		if v := &s.versions[number-1]; v.Approved == nil {
			v.Approver, v.Approved = by, &at
		}
		return nil
	})
}

// AddEvent implements Store.
func (m *Memory) AddEvent(_ context.Context, project string, e Event, message json.RawMessage) (int64, error) {
	err := m.write(project, func(s *space) error {
		if _, ok := s.ids[e.ID]; ok && e.ID != "" {
			return ErrExists
		}
		m.seq++
		e.Seq = m.seq
		if e.ID != "" {
			s.ids[e.ID] = len(s.events)
		}
		s.events = append(s.events, e)
		if message != nil {
			m.next++
			m.messages = append(m.messages, &waiting{Message: Message{ID: m.next, Project: project, Body: message}})
		}
		return nil
	})
	return e.Seq, err
}

// EventByID implements Store.
func (m *Memory) EventByID(_ context.Context, project, id string) (e Event, err error) {
	err = m.read(project, func(s *space) error {
		i, ok := s.ids[id]
		if !ok {
			return ErrNotFound
		}
		e = s.events[i]
		return nil
	})
	return e, err
}

// Events implements Store.
func (m *Memory) Events(_ context.Context, project string, f Filter) (out []Event, err error) {
	out = []Event{}
	err = m.read(project, func(s *space) error {
		for _, e := range slices.Backward(s.events) {
			if len(out) == f.Limit {
				break
			}
			if (f.Before == 0 || e.Seq < f.Before) && (f.Outcome == "" || slices.Contains(e.Outcomes, f.Outcome)) {
				out = append(out, e)
			}
		}
		return nil
	})
	return out, err
}

// Each implements Store.
func (m *Memory) Each(ctx context.Context, project string, from, to time.Time, f func(Event) error) error {
	var all []Event
	if err := m.read(project, func(s *space) error { all = s.events[:len(s.events):len(s.events)]; return nil }); err != nil {
		return err
	}
	for _, e := range all {
		if e.At.Before(from) || !e.At.Before(to) {
			continue
		}
		if err := f(e); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// Waiting implements Store.
func (m *Memory) Waiting(_ context.Context, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, w := range m.messages {
		if !w.due.After(now) {
			out = append(out, w.Project)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Due implements Store.
func (m *Memory) Due(_ context.Context, project string, now, until time.Time, limit int) ([]Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Message
	for _, w := range m.messages {
		if len(out) < limit && w.Project == project && !w.due.After(now) {
			w.due = until
			w.Attempts++
			out = append(out, w.Message)
		}
	}
	return out, nil
}

// Delivered implements Store.
func (m *Memory) Delivered(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = slices.DeleteFunc(m.messages, func(w *waiting) bool { return w.ID == id })
	return nil
}

// Failed implements Store.
func (m *Memory) Failed(ctx context.Context, id int64, next *time.Time, why string) error {
	m.mu.Lock()
	for _, w := range m.messages {
		if w.ID != id {
			continue
		}
		if next != nil {
			w.due = *next
			break
		}
		s := m.projects[w.Project]
		s.log = append(s.log, Entry{At: time.Now(), Who: "webhook", What: "gave up on a message: " + why})
	}
	m.mu.Unlock()
	if next == nil {
		return m.Delivered(ctx, id)
	}
	return nil
}

// Log implements Store.
func (m *Memory) Log(_ context.Context, project string, limit int) (out []Entry, err error) {
	out = []Entry{}
	err = m.read(project, func(s *space) error {
		for _, e := range slices.Backward(s.log) {
			if len(out) == limit {
				break
			}
			out = append(out, e)
		}
		return nil
	})
	return out, err
}
