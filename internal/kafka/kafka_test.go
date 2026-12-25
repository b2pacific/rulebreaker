package kafka

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/b2pacific/rulebreaker/internal/service"
	"github.com/b2pacific/rulebreaker/internal/store"
)

func TestBridge(t *testing.T) {
	cluster, err := kfake.NewCluster(kfake.SeedTopics(1, "events", "decisions"))
	if err != nil {
		t.Fatal(err)
	}
	defer cluster.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	s := service.New(store.NewMemory())
	if _, err := s.CreateProject(ctx, "p", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, "p", "event a { user text }\noutcome o\nrule r on a when count(a by user, 1h) >= 2 then o", "", "ann"); err != nil {
		t.Fatal(err)
	}
	if err := s.Approve(ctx, "p", 1, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := s.GoLive(ctx, "p", 1, "ann"); err != nil {
		t.Fatal(err)
	}

	c, err := kgo.NewClient(kgo.SeedBrokers(cluster.ListenAddrs()...), kgo.ConsumeTopics("decisions"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	send := func(values ...string) {
		for _, v := range values {
			if err := c.ProduceSync(ctx, &kgo.Record{Topic: "events", Value: []byte(v)}).FirstErr(); err != nil {
				t.Fatal(err)
			}
		}
	}
	event := `{"project":"p","type":"a","fields":{"user":"u"}}`
	send(event, "nonsense", `{"project":"q","type":"a"}`, `{"project":"p","type":"b"}`, `{"project":"p","id":"x","type":"a","fields":{"user":"u"}}`, `{"project":"p","id":"x","type":"a","fields":{"user":"u"}}`)

	run := func() (stop func()) {
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		b := &Bridge{Service: s, Brokers: cluster.ListenAddrs(), In: "events", Out: "decisions", Group: "g", Log: slog.New(slog.DiscardHandler)}
		go func() { done <- b.Run(ctx) }()
		return func() {
			cancel()
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
	}
	var got []string
	read := func(n int) {
		for len(got) < n && ctx.Err() == nil {
			for r := range c.PollFetches(ctx).RecordsAll() {
				got = append(got, string(r.Value))
			}
		}
	}
	stop := run()
	read(3)
	time.Sleep(200 * time.Millisecond) // let it commit
	stop()
	stop = run() // goes on where it stopped
	send(event)
	read(4)
	stop()
	if len(got) != 4 || !strings.Contains(got[0], `"id":"events/0/0"`) || strings.Contains(got[0], `"outcome"`) || !strings.Contains(got[1], `"outcome":"o"`) || got[1] != got[2] || !strings.Contains(got[3], `"value":3`) {
		t.Errorf("got %d:\n%s", len(got), strings.Join(got, "\n"))
	}
}
