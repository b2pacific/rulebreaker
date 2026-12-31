package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMemory(t *testing.T) { behaves(t, NewMemory()) }

func TestPostgres(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("DATABASE_URL is not set")
		}
		t.Skip("DATABASE_URL is not set")
	}
	p, err := Open(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(t.Context(), url); err == nil || !strings.Contains(err.Error(), "another rulebreaker") {
		t.Errorf("a second process must be refused: %v", err)
	}
	if _, err := p.pool.Exec(t.Context(), "TRUNCATE projects, versions, events, messages, log"); err != nil {
		t.Fatal(err)
	}
	behaves(t, p)
	// The process must notice when it loses the lock, and only then.
	watch := func(limit time.Duration) error {
		ctx, cancel := context.WithTimeout(t.Context(), limit)
		defer cancel()
		return p.Watch(ctx, 10*time.Millisecond)
	}
	if err := watch(200 * time.Millisecond); err != nil {
		t.Errorf("the lock is still held: %v", err)
	}
	if _, err := p.pool.Exec(t.Context(), "SELECT pg_terminate_backend($1::int)", p.lock.Conn().PgConn().PID()); err != nil {
		t.Fatal(err)
	}
	if err := watch(5 * time.Second); err == nil || !strings.Contains(err.Error(), "lost the database connection") {
		t.Errorf("the lock is gone: %v", err)
	}
	p.Close()
	if p, err = Open(t.Context(), url); err != nil {
		t.Fatalf("the lock must be free again: %v", err)
	}
	p.Close()
}

func behaves(t *testing.T, s Store) {
	ctx, now := t.Context(), time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	is := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	}
	must(s.CreateProject(ctx, Project{ID: "a", Name: "A", Created: now}))
	must(s.CreateProject(ctx, Project{ID: "b", Name: "B", Created: now}))
	is(s.CreateProject(ctx, Project{ID: "a", Created: now}), ErrExists)
	if ps, err := s.Projects(ctx); err != nil || len(ps) != 2 || ps[0].ID != "a" {
		t.Fatalf("%v, %v", ps, err)
	}

	// Nothing works on a project that does not exist.
	_, err := s.Project(ctx, "x")
	is(err, ErrNotFound)
	_, err = s.AddVersion(ctx, "x", Version{Created: now})
	is(err, ErrNotFound)
	_, err = s.Versions(ctx, "x")
	is(err, ErrNotFound)
	_, err = s.Log(ctx, "x", 1)
	is(err, ErrNotFound)
	_, err = s.AddEvent(ctx, "x", Event{At: now, Body: json.RawMessage("{}"), Decision: json.RawMessage("{}")}, nil)
	is(err, ErrNotFound)
	is(s.UpdateProject(ctx, Project{ID: "x"}, Entry{At: now}), ErrNotFound)

	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			if _, err := s.AddVersion(ctx, "a", Version{Source: fmt.Sprint(i), Author: "ann", Created: now}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	vs, err := s.Versions(ctx, "a")
	if err != nil || len(vs) != 10 || vs[0].Number != 10 || vs[9].Number != 1 {
		t.Fatalf("%v, %v", vs, err)
	}
	must(s.Approve(ctx, "a", 3, "bob", now))
	must(s.Approve(ctx, "a", 3, "eve", now.Add(time.Hour)))
	is(s.Approve(ctx, "a", 11, "bob", now), ErrNotFound)
	if v, err := s.Version(ctx, "a", 3); err != nil || v.Approver != "bob" || !v.Approved.Equal(now) {
		t.Fatalf("the first approval must stay: %+v, %v", v, err)
	}
	_, err = s.Version(ctx, "b", 1)
	is(err, ErrNotFound)

	must(s.UpdateProject(ctx, Project{ID: "a", Live: 3, Silent: 4, Webhook: "http://x", Secret: "s"}, Entry{At: now, Who: "bob", What: "live 3"}))
	if p, err := s.Project(ctx, "a"); err != nil || p.Name != "A" || p.Live != 3 || p.Silent != 4 || p.Secret != "s" {
		t.Fatalf("%+v, %v", p, err)
	}

	add := func(project, id string, at time.Time, outcomes []string, message string) error {
		var m json.RawMessage
		if message != "" {
			m = json.RawMessage(message)
		}
		_, err := s.AddEvent(ctx, project, Event{ID: id, At: at, Body: json.RawMessage(`{"n":1}`), Version: 3, Decision: json.RawMessage(`{"given":[]}`), Outcomes: outcomes}, m)
		return err
	}
	for i := range 6 {
		must(add("a", fmt.Sprint("e", i), now.Add(time.Duration(i/2)*time.Minute), []string{[]string{"lock", "allow"}[i%2]}, `{"m":1}`))
	}
	is(add("a", "e1", now, nil, `{"m":"twice"}`), ErrExists)
	must(add("b", "e1", now, nil, "")) // another project may use the same id
	must(add("b", "", now, nil, ""))
	must(add("b", "", now, nil, ""))
	if e, err := s.EventByID(ctx, "a", "e1"); err != nil || e.Version != 3 || !e.At.Equal(now) || e.Watched != nil {
		t.Fatalf("%+v, %v", e, err)
	}
	_, err = s.EventByID(ctx, "a", "e9")
	is(err, ErrNotFound)
	page, err := s.Events(ctx, "a", Filter{Outcome: "lock", Limit: 2})
	if err != nil || len(page) != 2 || page[0].ID != "e4" || page[1].ID != "e2" {
		t.Fatalf("%v, %v", page, err)
	}
	if page, err = s.Events(ctx, "a", Filter{Outcome: "lock", Limit: 2, Before: page[1].Seq}); err != nil || len(page) != 1 || page[0].ID != "e0" {
		t.Fatalf("%v, %v", page, err)
	}
	var ids []string
	must(s.Each(ctx, "a", now.Add(time.Minute), now.Add(2*time.Minute), func(e Event) error { ids = append(ids, e.ID); return nil }))
	if fmt.Sprint(ids) != "[e2 e3]" {
		t.Fatalf("%v", ids)
	}
	stop := errors.New("stop")
	is(s.Each(ctx, "a", now, now.Add(time.Hour), func(Event) error { return stop }), stop)

	// Messages. The refused event must not have left one.
	must(add("b", "m", now, nil, `{"m":2}`))
	if ps, err := s.Waiting(ctx, now); err != nil || fmt.Sprint(ps) != "[a b]" {
		t.Fatalf("%v, %v", ps, err)
	}
	ms, err := s.Due(ctx, "a", now, now.Add(time.Minute), 100)
	if err != nil || len(ms) != 6 || ms[0].Attempts != 1 || ms[0].Project != "a" {
		t.Fatalf("%v, %v", ms, err)
	}
	if again, _ := s.Due(ctx, "a", now, now.Add(time.Minute), 100); len(again) != 0 {
		t.Fatal("messages in delivery must be hidden")
	}
	if ps, err := s.Waiting(ctx, now); err != nil || fmt.Sprint(ps) != "[b]" {
		t.Fatalf("%v, %v", ps, err)
	}
	for _, m := range ms[2:] {
		must(s.Delivered(ctx, m.ID))
	}
	later := now.Add(2 * time.Minute)
	must(s.Failed(ctx, ms[0].ID, &later, "no answer"))
	must(s.Failed(ctx, ms[1].ID, nil, "no answer"))
	if ms, _ = s.Due(ctx, "a", now.Add(time.Minute), later, 100); len(ms) != 0 {
		t.Fatal("too early")
	}
	if ms, _ = s.Due(ctx, "a", later, later, 100); len(ms) != 1 || ms[0].Attempts != 2 {
		t.Fatalf("%v", ms)
	}
	if log, err := s.Log(ctx, "a", 10); err != nil || len(log) != 2 || log[0].Who != "webhook" || log[1].What != "live 3" {
		t.Fatalf("%v, %v", log, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Each(ctx, "a", now, later, func(Event) error { return nil }); err == nil {
		t.Error("a cancelled read must say so")
	}
}
