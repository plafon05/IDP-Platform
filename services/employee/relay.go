package main

import (
	"context"
	"encoding/json"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
	"log/slog"
	"os"
	"strings"
	"time"
)

func (a *app) relay(ctx context.Context) {
	transport := &kafka.Transport{SASL: plain.Mechanism{Username: "employee", Password: os.Getenv("KAFKA_PASSWORD")}}
	defer transport.CloseIdleConnections()
	writer := &kafka.Writer{Transport: transport, Balancer: &kafka.Hash{}, Addr: kafka.TCP(strings.Split(os.Getenv("KAFKA_BROKERS"), ",")...), RequiredAcks: kafka.RequireAll, WriteTimeout: 5 * time.Second}
	defer writer.Close()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		a.publish(ctx, writer)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
func (a *app) publish(ctx context.Context, writer *kafka.Writer) {
	if _, err := a.db.Exec(ctx, "UPDATE outbox SET payload='{}',expired_at=now() WHERE topic='employee.auth-mail' AND published_at IS NULL AND expired_at IS NULL AND expires_at<=now()"); err != nil {
		slog.Warn("outbox expiration failed", "service", "employee", "error_code", "DATABASE_FAILURE")
		return
	}
	owner, err := randomToken()
	if err != nil {
		return
	}
	// The claim is a short DB statement. Kafka I/O happens after it commits.
	var id, topic, cid, aggregate, event string
	var version int64
	var payload json.RawMessage
	var occurred time.Time
	err = a.db.QueryRow(ctx, `WITH candidate AS (
 SELECT o.event_id FROM outbox o WHERE o.published_at IS NULL AND o.expired_at IS NULL AND (o.expires_at IS NULL OR o.expires_at>now())
 AND (o.locked_until IS NULL OR o.locked_until<now())
 AND NOT EXISTS(SELECT 1 FROM outbox prior WHERE prior.aggregate_id=o.aggregate_id AND prior.published_at IS NULL AND prior.expired_at IS NULL
 AND (prior.expires_at IS NULL OR prior.expires_at>now()) AND (prior.occurred_at,prior.event_id)<(o.occurred_at,o.event_id))
 ORDER BY o.occurred_at,o.event_id FOR UPDATE SKIP LOCKED LIMIT 1
 ) UPDATE outbox o SET locked_until=now()+interval '15 seconds',lock_owner=md5($1)::uuid,attempts=attempts+1
 FROM candidate c WHERE o.event_id=c.event_id RETURNING o.event_id::text,o.topic,o.correlation_id,o.aggregate_id::text,o.event_type,o.aggregate_version,o.payload,o.occurred_at`, owner).Scan(&id, &topic, &cid, &aggregate, &event, &version, &payload, &occurred)
	if err != nil {
		return
	}
	body, err := json.Marshal(map[string]any{"event_id": id, "event_type": event, "aggregate_id": aggregate, "aggregate_version": version, "schema_version": 1, "occurred_at": occurred, "correlation_id": cid, "causation_id": nil, "payload": payload})
	if err != nil {
		return
	}
	timeout, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err = writer.WriteMessages(timeout, kafka.Message{Topic: topic, Key: []byte(aggregate), Value: body, Headers: []kafka.Header{{Key: "correlation_id", Value: []byte(cid)}}}); err != nil {
		slog.Warn("Kafka publication failed", "service", "employee", "event_id", id, "correlation_id", cid)
		return
	}
	if _, err = a.db.Exec(ctx, "UPDATE outbox SET published_at=now(),payload=CASE WHEN topic='employee.auth-mail' THEN '{}'::jsonb ELSE payload END,locked_until=NULL WHERE event_id=$1 AND lock_owner=md5($2)::uuid", id, owner); err != nil {
		slog.Warn("outbox acknowledgement failed", "event_id", id, "correlation_id", cid, "error_code", "DATABASE_FAILURE")
	}
}
