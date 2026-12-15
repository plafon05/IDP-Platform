package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

type envelope struct {
	CausationID   *string         `json:"causation_id"`
	ID            string          `json:"event_id"`
	Type          string          `json:"event_type"`
	Aggregate     string          `json:"aggregate_id"`
	Version       int64           `json:"aggregate_version"`
	Schema        int             `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CorrelationID string          `json:"correlation_id"`
	Payload       json.RawMessage `json:"payload"`
}
type eventBus struct {
	brokers   []string
	transport *kafka.Transport
}

const developmentTopic = "development.events.v1"

func newEventBus() (*eventBus, error) {
	if os.Getenv("KAFKA_BROKERS") == "" || os.Getenv("KAFKA_PASSWORD") == "" {
		return nil, errors.New("Kafka brokers and credentials required")
	}
	return &eventBus{brokers: strings.Split(os.Getenv("KAFKA_BROKERS"), ","), transport: &kafka.Transport{SASL: plain.Mechanism{Username: "development", Password: os.Getenv("KAFKA_PASSWORD")}}}, nil
}
func pause(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func enqueue(ctx context.Context, tx pgx.Tx, r *http.Request, event, id string, version int64, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,correlation_id)
 VALUES(gen_random_uuid(),$1,$2,$3,1,clock_timestamp(),$4,$5)`, event, id, version, encoded, r.Header.Get("X-Request-ID"))
	return err
}

func (a *app) relay(ctx context.Context, bus *eventBus) {
	writer := &kafka.Writer{Addr: kafka.TCP(bus.brokers...), Topic: developmentTopic, Transport: bus.transport,
		Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, WriteTimeout: 5 * time.Second, MaxAttempts: 1}
	defer writer.Close()
	for ctx.Err() == nil {
		err := a.publish(ctx, writer)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("Development outbox publication pending")
		}
		pause(ctx, time.Second)
	}
}

func (a *app) publish(ctx context.Context, writer *kafka.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var event envelope
	var owner string
	err := a.db.QueryRow(ctx, `WITH candidate AS (
 SELECT o.event_id FROM outbox o WHERE o.published_at IS NULL AND o.next_attempt_at<=now()
 AND (o.locked_until IS NULL OR o.locked_until<now())
 AND NOT EXISTS(SELECT 1 FROM outbox p WHERE p.aggregate_id=o.aggregate_id AND p.sequence<o.sequence AND p.published_at IS NULL)
 ORDER BY o.sequence FOR UPDATE SKIP LOCKED LIMIT 1
 ) UPDATE outbox o SET locked_until=now()+interval '20 seconds',lock_owner=gen_random_uuid(),attempts=attempts+1,
 next_attempt_at=now()+make_interval(secs=>least(60,power(2,least(o.attempts,6))))
 FROM candidate c WHERE o.event_id=c.event_id RETURNING o.event_id::text,o.event_type,o.aggregate_id::text,
 o.aggregate_version,o.schema_version,o.occurred_at,o.correlation_id::text,o.payload,o.lock_owner::text`).
		Scan(&event.ID, &event.Type, &event.Aggregate, &event.Version, &event.Schema, &event.OccurredAt, &event.CorrelationID, &event.Payload, &owner)
	if err != nil {
		return err
	}
	body, err := json.Marshal(event)
	if err != nil {
		return err
	}
	send, stop := context.WithTimeout(ctx, 5*time.Second)
	err = writer.WriteMessages(send, kafka.Message{Key: []byte(event.Aggregate), Value: body})
	stop()
	if err != nil {
		return err
	}
	_, err = a.db.Exec(ctx, "UPDATE outbox SET published_at=now(),locked_until=NULL WHERE event_id=$1 AND lock_owner=$2", event.ID, owner)
	return err
}
