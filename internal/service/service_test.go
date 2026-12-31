package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/lang"
	"github.com/b2pacific/rulebreaker/internal/store"
)

const rules = `event login { user text
 success bool
 bad bool optional }
outcome lock
outcome alert
rule lockout on login when count(login by user where not success, 10m) >= 3 then lock
rule after on login when count(lock by user, 1h) > 0 then alert
`

type fixture struct {
	*Service
	t   *testing.T
	now time.Time
}

func start(t *testing.T) *fixture {
	f := &fixture{Service: New(store.NewMemory()), t: t, now: time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)}
	f.Now = func() time.Time { return f.now }
	if _, err := f.CreateProject(t.Context(), "p", "", "ann"); err != nil {
		t.Fatal(err)
	}
	f.live(rules)
	return f
}

func (f *fixture) save(src string) int {
	f.t.Helper()
	v, err := f.Save(f.t.Context(), "p", src, "", "ann")
	if err != nil {
		f.t.Fatal(err)
	}
	return v.Number
}

func (f *fixture) live(src string) int {
	f.t.Helper()
	n := f.save(src)
	if err := errors.Join(f.Approve(f.t.Context(), "p", n, "bob"), f.GoLive(f.t.Context(), "p", n, "bob")); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) send(id, user string, success bool) string {
	f.t.Helper()
	f.now = f.now.Add(time.Second)
	a, err := f.Decide(f.t.Context(), "p", fmt.Appendf(nil, `{"id":%q,"type":"login","fields":{"user":%q,"success":%v}}`, id, user, success))
	if err != nil {
		f.t.Fatal(err)
	}
	var d engine.Decision
	if err := json.Unmarshal(a.Decision, &d); err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, g := range d.Given {
		out = append(out, g.Outcome)
	}
	return strings.Join(out, " ")
}

func TestLife(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	f.send("", "u", false)
	f.send("x", "u", false)
	if got := f.send("x", "u", false); got != "" { // sent twice, counts once
		t.Fatalf("got %q", got)
	}
	// A restart, and a change of the rules, keep what happened.
	f.states = map[string]*state{}
	if got := f.send("", "u", false); got != "lock" {
		t.Fatalf("got %q", got)
	}
	if got := f.send("", "u", true); got != "lock alert" {
		t.Fatalf("got %q", got)
	}
	n := f.live(strings.Replace(rules, ">= 3", ">= 9", 1))
	if got := f.send("", "u", true); got != "alert" {
		t.Fatalf("the lock of the old version must count: %q", got)
	}
	// A silent run decides on its own, but its decisions do not count.
	if err := f.Watch(ctx, "p", 1, "ann"); err != nil {
		t.Fatal(err)
	}
	if got := f.send("", "u", false); got != "alert" {
		t.Fatalf("got %q", got)
	}
	es, err := f.Store.Events(ctx, "p", store.Filter{Limit: 1})
	if err != nil || es[0].Version != n || es[0].Silent != 1 || !strings.Contains(string(es[0].Watched), `"lock"`) {
		t.Fatalf("%+v, %v", es, err)
	}
	// Back to version 1.
	if err := f.GoLive(ctx, "p", 1, "ann"); err != nil {
		t.Fatal(err)
	}
	if p, _ := f.Store.Project(ctx, "p"); p.Live != 1 || p.Silent != 0 {
		t.Fatalf("%+v", p)
	}
	if got := f.send("", "u", true); got != "lock alert" {
		t.Fatalf("got %q", got)
	}
}

type failing struct {
	store.Store
	fail bool
}

func (f *failing) AddEvent(ctx context.Context, p string, e store.Event, m json.RawMessage) (int64, error) {
	if f.fail {
		return 0, errors.New("the disk is full")
	}
	return f.Store.AddEvent(ctx, p, e, m)
}

func TestEventThatIsNotStoredDoesNotCount(t *testing.T) {
	f := start(t)
	s := &failing{Store: f.Store}
	f.Store = s
	f.send("", "u", false)
	f.send("", "u", false)
	s.fail = true
	if _, err := f.Decide(t.Context(), "p", []byte(`{"type":"login","fields":{"user":"u","success":false}}`)); err == nil {
		t.Fatal("no error")
	}
	s.fail = false
	if got := f.send("", "u", true); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := f.send("", "u", false); got != "lock" {
		t.Fatalf("got %q", got)
	}
}

func TestRefuses(t *testing.T) {
	f := start(t)
	f.TwoPeople = true
	ctx := t.Context()
	n := f.save(rules)
	for name, c := range map[string]struct{ err, want error }{
		"own approval":     {f.Approve(ctx, "p", n, "ann"), ErrRefused},
		"not approved":     {f.GoLive(ctx, "p", n, "ann"), ErrRefused},
		"no such version":  {f.GoLive(ctx, "p", 99, "ann"), store.ErrNotFound},
		"silent is live":   {f.Watch(ctx, "p", 1, "ann"), ErrRefused},
		"bad webhook":      {f.SetWebhook(ctx, "p", "ftp://x", "ann"), ErrInvalid},
		"password in it":   {f.SetWebhook(ctx, "p", "http://a:b@x", "ann"), ErrInvalid},
		"bad project name": {func() error { _, err := f.CreateProject(ctx, "../x", "", "ann"); return err }(), ErrInvalid},
		"rules with mistakes": {func() error {
			var ps lang.Problems
			if _, err := f.Save(ctx, "p", "rule", "", "ann"); !errors.As(err, &ps) {
				return err
			}
			return ErrInvalid
		}(), ErrInvalid},
		"future": {func() error {
			_, err := f.Decide(ctx, "p", []byte(`{"type":"login","at":"2027-01-01T00:00:00Z","fields":{"user":"u","success":true}}`))
			return err
		}(), engine.ErrEvent},
	} {
		if !errors.Is(c.err, c.want) {
			t.Errorf("%s: %v, want %v", name, c.err, c.want)
		}
	}
	if err := f.GoLive(ctx, "p", 0, "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(ctx, "p", []byte(`{}`)); !errors.Is(err, ErrNoRules) {
		t.Errorf("got %v", err)
	}
}

func TestBacktest(t *testing.T) {
	f := start(t)
	for range 5 {
		f.send("", "u", false)
	}
	load := func(s string) *lang.Program {
		p, err := lang.Load(s)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	old, next := load(rules), load(strings.Replace(rules, ">= 3", ">= 5", 1))
	b, err := f.Backtest(t.Context(), old, next, Past{Project: "p", To: f.now.Add(time.Hour)})
	if err != nil || b.Events != 5 || b.Before.Given["lock"] != 3 || b.After.Given["lock"] != 1 || b.Changed != 3 || len(b.Samples) != 3 {
		t.Fatalf("%+v, %v", b, err)
	}
	var own []json.RawMessage
	for i := range 4 {
		own = append(own, fmt.Appendf(nil, `{"type":"login","at":"2026-01-01T00:00:0%dZ","fields":{"user":"u","success":false,"bad":%v}}`, i, i == 3))
	}
	own = append(own, []byte(`{"type":"other"}`))
	if b, err = f.Backtest(t.Context(), nil, old, Past{Events: own, Label: "bad"}); err != nil || b.Events != 4 || b.Unfit != 1 || b.Bad != 1 || b.After.Right["lock"] != 1 || b.After.Given["lock"] != 2 || b.Before != nil {
		t.Fatalf("%+v, %v", b, err)
	}
}

// leaving is a store in which the caller leaves while it works.
type leaving struct {
	store.Store
	leave func()
	loads int
}

func (l *leaving) Each(ctx context.Context, p string, from, to time.Time, f func(store.Event) error) error {
	l.loads++
	l.leave()
	return l.Store.Each(ctx, p, from, to, f)
}

func (l *leaving) AddEvent(ctx context.Context, p string, e store.Event, m json.RawMessage) (int64, error) {
	l.leave()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return l.Store.AddEvent(ctx, p, e, m)
}

func TestCallerWhoLeavesHoldsUpNobody(t *testing.T) {
	f := start(t)
	f.send("", "u", false)
	s := &leaving{Store: f.Store}
	f.Store, f.states = s, map[string]*state{}
	decide := func() error {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s.leave = cancel
		_, err := f.Decide(ctx, "p", []byte(`{"type":"login","fields":{"user":"u","success":false}}`))
		return err
	}
	if err := decide(); !errors.Is(err, context.Canceled) {
		t.Errorf("it left while the events were loaded: %v", err)
	}
	if err := decide(); err != nil {
		t.Errorf("it left while the event was stored: %v", err)
	}
	s.leave = func() {}
	if got := f.send("", "u", false); got != "lock" {
		t.Errorf("got %q", got)
	}
	if es, err := f.Store.Events(t.Context(), "p", store.Filter{Limit: 9}); err != nil || len(es) != 3 || s.loads != 1 {
		t.Errorf("%d events, loaded %d times, %v", len(es), s.loads, err)
	}
}

func TestOnlyOtherVersionsLoadAgain(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	f.send("", "u", false)
	s := &leaving{Store: f.Store, leave: func() {}}
	f.Store = s
	n := f.save(rules + "# the same\n")
	if err := errors.Join(f.Approve(ctx, "p", n, "bob"), f.SetWebhook(ctx, "p", "http://example.com", "bob")); err != nil {
		t.Fatal(err)
	}
	f.send("", "u", false)
	if got := f.send("", "u", false); got != "lock" || s.loads != 0 {
		t.Errorf("got %q, loaded %d times", got, s.loads)
	}
	if ps, err := s.Waiting(ctx, f.now); err != nil || len(ps) != 1 {
		t.Errorf("the new webhook gets no message: %v, %v", ps, err)
	}
	if err := f.GoLive(ctx, "p", n, "bob"); err != nil {
		t.Fatal(err)
	}
	if got := f.send("", "u", true); got != "lock alert" || s.loads != 1 {
		t.Errorf("got %q, loaded %d times", got, s.loads)
	}
}

func TestImpossibleProjectIsNotLookedUp(t *testing.T) {
	// Postgres cannot even be asked for this name, which is no reason to try again.
	if _, err := New(nil).Decide(t.Context(), "p\x00", nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("%v", err)
	}
}

func TestSlowWebhookHoldsUpOnlyItsOwnMessages(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	release, stuck, arrived := make(chan struct{}), make(chan struct{}, 40), make(chan struct{}, 1)
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { stuck <- struct{}{}; <-release }))
	fast := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { arrived <- struct{}{} }))
	defer fast.Close()
	defer slow.Close()
	defer close(release)
	s := New(store.NewMemory())
	message := func(project string) {
		e := store.Event{At: time.Now(), Body: json.RawMessage("{}"), Decision: json.RawMessage("{}")}
		if _, err := s.Store.AddEvent(ctx, project, e, json.RawMessage("{}")); err != nil {
			t.Fatal(err)
		}
	}
	for project, address := range map[string]string{"slow": slow.URL, "fast": fast.URL} {
		_, err := s.CreateProject(ctx, project, "", "ann")
		if err = errors.Join(err, s.SetWebhook(ctx, project, address, "ann")); err != nil {
			t.Fatal(err)
		}
	}
	for range 40 { // more than are sent at once
		message("slow")
	}
	sender, done := &Sender{Store: s.Store, Client: Client(true), Log: slog.New(slog.DiscardHandler), Tries: 3, Pause: time.Second}, make(chan struct{})
	go func() { sender.Run(ctx); close(done) }()
	<-stuck
	message("fast")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Error("the message waits for the slow webhook")
	}
	cancel()
	<-done
}

func TestWebhook(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	status, got := http.StatusInternalServerError, 0
	secret := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Rulebreaker-Signature") != Sign(secret, r.Header.Get("Rulebreaker-Time"), body) || !strings.Contains(string(body), `"lock"`) {
			t.Errorf("bad message %s", body)
		}
		got++
		w.WriteHeader(status)
	}))
	defer srv.Close()
	if err := f.SetWebhook(ctx, "p", srv.URL, "ann"); err != nil {
		t.Fatal(err)
	}
	p, _ := f.Store.Project(ctx, "p")
	secret = p.Secret
	for range 3 {
		f.send("", "u", false)
	}
	s := &Sender{Store: f.Store, Client: Client(true), Log: slog.New(slog.DiscardHandler), Tries: 3, Pause: time.Second}
	at := f.now
	once := func(after time.Duration) {
		at = at.Add(after)
		if _, err := s.Once(ctx, "p", at); err != nil {
			t.Fatal(err)
		}
	}
	once(0)
	once(0) // must wait
	status = http.StatusOK
	once(time.Second)
	once(time.Hour)
	if got != 2 {
		t.Errorf("sent %d times, want 2", got)
	}
	// Addresses inside the network are refused, and the sender gives up.
	s.Client, s.Tries = Client(false), 1
	f.send("", "u", false)
	once(time.Hour)
	log, _ := f.Store.Log(ctx, "p", 1)
	if got != 2 || !strings.Contains(log[0].What, "private address 127.0.0.1") {
		t.Errorf("sent %d times, log %v", got, log)
	}
}

func TestPublic(t *testing.T) {
	for ip, want := range map[string]bool{"8.8.8.8": true, "2606:4700::1111": true, "127.0.0.1": false, "10.1.1.1": false, "169.254.169.254": false, "::1": false, "fd00::1": false, "0.0.0.0": false, "100.100.1.1": false, "64:ff9b::a01:101": false} {
		if public(netip.MustParseAddr(ip)) != want {
			t.Errorf("%s: want %v", ip, want)
		}
	}
}

func TestSuggest(t *testing.T) {
	got := Suggest("reading", []map[string]any{
		{"device": "a", "temp": -3.5, "count": 12.0, "ok": true, "tags": []any{1}, "user-id": "x", "mixed": 1.0},
		{"device": "b", "temp": 20.0, "count": 3.0, "ok": false, "mixed": "x", "note": "hi"},
	})
	want := `# "mixed" was left out: it is not always of the same type.
# "tags" was left out: it is not a number, a text or true/false.
# "user-id" was left out: its name has other signs than letters, digits and _, or is a word of the language.
event reading {
  count number 0..1000 whole
  device text
  note text optional
  ok bool
  temp number -1000..1000
}`
	if got != want {
		t.Errorf("got\n%s", got)
	}
	if _, err := lang.Load(got); err != nil {
		t.Error(err)
	}
}
