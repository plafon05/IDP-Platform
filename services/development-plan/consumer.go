package main

import (
	"context"
	"encoding/json"
	"errors"
	"idp-platform/kafkaconsumer"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
)

func (a *app) stream(bus *eventBus, store *kafkaconsumer.Store, policy kafkaconsumer.Policy) *kafkaconsumer.Stream {
	return &kafkaconsumer.Stream{Store: store, Policy: policy,
		Reader: kafka.ReaderConfig{Brokers: bus.brokers, Dialer: &kafka.Dialer{SASLMechanism: bus.transport.SASL, Timeout: 5 * time.Second},
			Topic: "talent.events.v1", GroupID: "development-talent-v1", StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second},
		Apply: func(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
			err := a.applyTalent(ctx, tx, message)
			if errors.Is(err, errInput) {
				return kafkaconsumer.ErrInvalid
			}
			return err
		},
	}
}

func readEnvelope(message kafka.Message) (envelope, error) {
	var event envelope
	if err := json.Unmarshal(message.Value, &event); err != nil {
		return event, errInput
	}
	event.CorrelationID = kafkaconsumer.NormalizeEmployeeCorrelation(message.Topic, event.CorrelationID)
	if !uuid(event.ID) || !uuid(event.Aggregate) || string(message.Key) != event.Aggregate ||
		!strings.HasPrefix(event.Type, strings.TrimSuffix(message.Topic, "events.v1")) || event.CausationID != nil && !uuid(*event.CausationID) || event.Schema != 1 || event.Version < 1 || !uuid(event.CorrelationID) || event.OccurredAt.IsZero() {
		return event, errInput
	}
	return event, nil
}

func (a *app) applyTalent(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	event, err := readEnvelope(message)
	if err != nil {
		return err
	}
	switch event.Type {
	case "talent.test_version_available.v1", "talent.test_version_access_changed.v1", "talent.test_assignment_created.v1", "talent.test_assignment_rejected.v1", "talent.test_result_finalized.v1":
		return consumeOnce(ctx, tx, event, a.applyTestEvent)
	case "talent.lms_result_updated.v1":
		return consumeOnce(ctx, tx, event, a.applyLearningResult)
	case "talent.competency_rule_rejected.v1", "talent.competency_level_changed.v2", "talent.competency_level_pending.v2":
		return consumeOnce(ctx, tx, event, a.applyRuleOutcome)
	}
	return kafkaconsumer.CheckVersion(event.Type, "talent.test_version_available.v1", "talent.test_version_access_changed.v1",
		"talent.test_assignment_created.v1", "talent.test_assignment_rejected.v1", "talent.test_result_finalized.v1",
		"talent.lms_result_updated.v1", "talent.competency_rule_rejected.v1", "talent.competency_level_changed.v1",
		"talent.competency_level_pending.v1", "talent.competency_level_changed.v2", "talent.competency_level_pending.v2")
}

func consumeOnce(ctx context.Context, tx pgx.Tx, event envelope, apply func(context.Context, pgx.Tx, envelope) error) error {
	tag, err := tx.Exec(ctx, "INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT DO NOTHING", event.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return apply(ctx, tx, event)
}

func (a *app) hireStream(bus *eventBus, store *kafkaconsumer.Store, policy kafkaconsumer.Policy) *kafkaconsumer.Stream {
	return &kafkaconsumer.Stream{Store: store, Policy: policy, Apply: a.applyHire, Reader: kafka.ReaderConfig{
		Brokers: bus.brokers, Dialer: &kafka.Dialer{SASLMechanism: bus.transport.SASL, Timeout: 5 * time.Second}, Topic: "employee.events.v1", GroupID: "development-adaptation-v1", StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second}}
}
