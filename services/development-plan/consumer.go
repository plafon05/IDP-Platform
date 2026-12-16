package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
)

func (a *app) consumeTalent(ctx context.Context, bus *eventBus) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers: bus.brokers, Dialer: &kafka.Dialer{SASLMechanism: bus.transport.SASL, Timeout: 5 * time.Second},
		Topic: "talent.events.v1", GroupID: "development-talent-v1", StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second,
	})
	defer reader.Close()
	for ctx.Err() == nil {
		message, err := reader.FetchMessage(ctx)
		if err != nil {
			pause(ctx, time.Second)
			continue
		}
		for delay := time.Second; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
			operation, cancel := context.WithTimeout(ctx, 8*time.Second)
			err = a.applyTalent(operation, message)
			if err == nil {
				err = reader.CommitMessages(operation, message)
			}
			cancel()
			if err == nil {
				break
			}
			if ctx.Err() == nil {
				slog.Warn("Development event awaiting retry", "partition", message.Partition, "offset", message.Offset)
			}
			pause(ctx, delay)
		}
	}
}

func (a *app) applyTalent(ctx context.Context, message kafka.Message) error {
	var event envelope
	if json.Unmarshal(message.Value, &event) != nil || !uuid(event.ID) || !uuid(event.Aggregate) || string(message.Key) != event.Aggregate ||
		event.Schema != 1 || event.Version < 1 || !uuid(event.CorrelationID) || event.OccurredAt.IsZero() {
		return errInput
	}
	switch event.Type {
	case "talent.test_version_available.v1", "talent.test_version_access_changed.v1", "talent.test_assignment_created.v1", "talent.test_assignment_rejected.v1", "talent.test_result_finalized.v1":
		return a.consumeOnce(ctx, event, a.applyTestEvent)
	case "talent.lms_result_updated.v1":
		return a.consumeOnce(ctx, event, a.applyLearningResult)
	case "talent.competency_rule_rejected.v1", "talent.competency_level_changed.v2", "talent.competency_level_pending.v2":
		return a.consumeOnce(ctx, event, a.applyRuleOutcome)
	}
	return nil
}

func (a *app) consumeOnce(ctx context.Context, event envelope, apply func(context.Context, pgx.Tx, envelope) error) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, "INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT DO NOTHING", event.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err = apply(ctx, tx, event); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
