// Package kafka reads events from a topic and writes decisions to another.
package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/b2pacific/rulebreaker/internal/engine"
	"github.com/b2pacific/rulebreaker/internal/service"
	"github.com/b2pacific/rulebreaker/internal/store"
)

// Bridge connects topics to the service. Each record is an event with the
// project it belongs to: {"project":"p","type":"login","fields":{...}}.
//
// An offset is committed only after the event is stored and its decision is
// written. After a crash some records come again; they are recognised by their
// id, count once, and get the same decision.
type Bridge struct {
	Service *service.Service
	Brokers []string
	In, Out string // topics; without Out decisions are only stored
	Group   string
	Log     *slog.Logger
}

// Run works until the context ends.
func (b *Bridge) Run(ctx context.Context) error {
	c, err := kgo.NewClient(kgo.SeedBrokers(b.Brokers...), kgo.ConsumeTopics(b.In), kgo.ConsumerGroup(b.Group),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		return fmt.Errorf("kafka: %w", err)
	}
	defer c.CloseAllowingRebalance()
	for {
		fetches := c.PollRecords(ctx, 500)
		if ctx.Err() != nil {
			return nil
		}
		fetches.EachError(func(topic string, partition int32, err error) {
			b.Log.Error("cannot read from kafka", "topic", topic, "partition", partition, "error", err)
		})
		var out []*kgo.Record
		for r := range fetches.RecordsAll() {
			answer, err := b.decide(ctx, r)
			if err != nil {
				return nil // only when the context ends
			}
			if answer != nil && b.Out != "" {
				out = append(out, &kgo.Record{Topic: b.Out, Key: r.Key, Value: answer})
			}
		}
		if len(out) > 0 {
			if err := c.ProduceSync(ctx, out...).FirstErr(); err != nil {
				return fmt.Errorf("kafka: write decisions: %w", err) // the offsets are not committed
			}
		}
		if err := c.CommitUncommittedOffsets(ctx); err != nil && ctx.Err() == nil {
			b.Log.Error("cannot commit to kafka", "error", err)
		}
		c.AllowRebalance()
	}
}

// decide handles one record. Records that can never work are logged and
// skipped. Other failures, such as a database that is away, are tried again,
// so that no event is lost.
func (b *Bridge) decide(ctx context.Context, r *kgo.Record) ([]byte, error) {
	where := fmt.Sprintf("%s/%d/%d", r.Topic, r.Partition, r.Offset)
	var fields map[string]json.RawMessage
	var project string
	err := json.Unmarshal(r.Value, &fields)
	if err == nil {
		err = json.Unmarshal(fields["project"], &project)
	}
	if err != nil {
		b.Log.Warn("skipped a record that is not an event", "record", where, "error", err)
		return nil, nil
	}
	delete(fields, "project")
	if _, ok := fields["id"]; !ok {
		fields["id"], _ = json.Marshal(where)
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return nil, nil
	}
	for wait := 100 * time.Millisecond; ; wait = min(2*wait, 10*time.Second) {
		a, err := b.Service.Decide(ctx, project, body)
		if err == nil {
			out, err := json.Marshal(map[string]any{"project": project, "id": a.ID, "seq": a.Seq, "version": a.Version, "decision": a.Decision})
			return out, err
		}
		if errors.Is(err, engine.ErrEvent) || errors.Is(err, store.ErrNotFound) || errors.Is(err, service.ErrNoRules) {
			b.Log.Warn("skipped an event", "record", where, "project", project, "error", err)
			return nil, nil
		}
		b.Log.Error("cannot decide, trying again", "record", where, "error", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
}
