package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
	"idp-platform/talent/internal/infrastructure/postgres"
)

const personnelTopic = "employee.events.v1"
const talentTopic = "talent.events.v1"

type envelope struct {
	ID            string          `json:"event_id"`
	Type          string          `json:"event_type"`
	Aggregate     string          `json:"aggregate_id"`
	Version       int64           `json:"aggregate_version"`
	Schema        int             `json:"schema_version"`
	OccurredAt    time.Time       `json:"occurred_at"`
	CorrelationID string          `json:"correlation_id"`
	CausationID   *string         `json:"causation_id"`
	Payload       json.RawMessage `json:"payload"`
}

type personnel struct {
	ID         string  `json:"employee_id"`
	HireID     string  `json:"hire_id"`
	Department *string `json:"department_id"`
	Manager    *string `json:"manager_id"`
	Position   *string `json:"position"`
	PositionID *string `json:"position_id"`
	Profile    *string `json:"position_profile_id"`
	Active     *bool   `json:"active"`
	Revision   int64   `json:"auth_revision"`
}

type department struct {
	ID       string  `json:"department_id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parent_id"`
	Revision int64   `json:"revision"`
}

func optionalUUID(id *string) bool {
	return id == nil || uuid(*id)
}

func putPersonnel(ctx context.Context, tx pgx.Tx, p personnel) error {
	if !uuid(p.ID) || !uuid(p.HireID) || !optionalUUID(p.Department) || !optionalUUID(p.Manager) ||
		!optionalUUID(p.Profile) || !optionalUUID(p.PositionID) || p.Position == nil || len([]rune(*p.Position)) > 200 || p.Active == nil || p.Revision < 1 {
		return errInput
	}
	return postgres.New(tx).PutPersonnel(ctx, postgres.PutPersonnelParams{
		EmployeeID: p.ID, HireID: p.HireID, DepartmentID: p.Department, ManagerID: p.Manager,
		Position: *p.Position, PositionID: p.PositionID, ProfileID: p.Profile, Active: *p.Active, Revision: p.Revision,
	})
}

func putDepartment(ctx context.Context, tx pgx.Tx, d department) error {
	if !uuid(d.ID) || !optionalUUID(d.ParentID) || d.ParentID != nil && *d.ParentID == d.ID || !textValid(d.Name, 200) || d.Revision < 1 {
		return errInput
	}
	return postgres.New(tx).PutDepartment(ctx, postgres.PutDepartmentParams{
		DepartmentID: d.ID, Name: d.Name, Revision: d.Revision, ParentID: d.ParentID,
	})
}

func (a *app) applyEvent(ctx context.Context, message kafka.Message) error {
	var event envelope
	if json.Unmarshal(message.Value, &event) != nil || event.Type == "" ||
		!uuid(event.ID) || !uuid(event.Aggregate) || event.Aggregate != string(message.Key) ||
		event.Version < 1 || event.Schema != 1 || event.OccurredAt.IsZero() || !uuid(event.CorrelationID) || !optionalUUID(event.CausationID) {
		return fmt.Errorf("invalid envelope: %w", errInput)
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, "INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT DO NOTHING", event.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	switch event.Type {
	case "employee.hired.v1", "employee.updated.v1", "employee.deactivated.v1":
		var payload personnel
		if json.Unmarshal(event.Payload, &payload) != nil || payload.ID != event.Aggregate || payload.Revision != event.Version {
			return fmt.Errorf("invalid personnel snapshot: %w", errInput)
		}
		err = putPersonnel(ctx, tx, payload)
	case "employee.organization_changed.v1":
		var payload department
		if json.Unmarshal(event.Payload, &payload) != nil || payload.ID != event.Aggregate || payload.Revision != event.Version {
			return fmt.Errorf("invalid department snapshot: %w", errInput)
		}
		err = putDepartment(ctx, tx, payload)
	case "development.test_assignment_requested.v1", "development.test_assignment_updated.v1", "development.test_assignment_cancelled.v1":
		err = applyTestAssignment(ctx, tx, event)
	case "development.competency_rule_triggered.v1":
		err = a.applyCompetencyRule(ctx, tx, event)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

type eventBus struct {
	brokers          []string
	dialer           *kafka.Dialer
	transport        *kafka.Transport
	ready            atomic.Bool
	snapshot         atomic.Bool
	developmentReady atomic.Bool
}

func newEventBus() (*eventBus, error) {
	brokers, password := os.Getenv("KAFKA_BROKERS"), os.Getenv("KAFKA_PASSWORD")
	if brokers == "" || password == "" {
		return nil, errors.New("Kafka brokers and credentials required")
	}
	mechanism := plain.Mechanism{Username: "talent", Password: password}
	return &eventBus{
		brokers:   strings.Split(brokers, ","),
		dialer:    &kafka.Dialer{Timeout: 5 * time.Second, SASLMechanism: mechanism},
		transport: &kafka.Transport{SASL: mechanism},
	}, nil
}

func (a *app) runWorkers(ctx context.Context, bus *eventBus) {
	var workers sync.WaitGroup
	workers.Add(4)
	if a.lms != nil {
		workers.Add(1)
		go func() { defer workers.Done(); a.syncLMS(ctx) }()
	}
	go func() { defer workers.Done(); a.consume(ctx, bus, personnelTopic, "talent-v1", &bus.ready) }()
	go func() {
		defer workers.Done()
		a.consume(ctx, bus, "development.events.v1", "talent-development-v1", &bus.developmentReady)
	}()
	go func() { defer workers.Done(); a.relay(ctx, bus) }()
	go func() { defer workers.Done(); a.syncSnapshots(ctx, bus) }()
	workers.Wait()
	bus.transport.CloseIdleConnections()
}

func pause(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (a *app) consume(ctx context.Context, bus *eventBus, topic, group string, ready *atomic.Bool) {
	reader := kafka.NewReader(kafka.ReaderConfig{
		Brokers: bus.brokers, Dialer: bus.dialer, Topic: topic, GroupID: group,
		StartOffset: kafka.FirstOffset, CommitInterval: 0, MaxBytes: 1e6, MaxWait: time.Second,
	})
	defer reader.Close()

	for ctx.Err() == nil {
		probe, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err := bus.dialer.LookupPartitions(probe, "tcp", bus.brokers[0], topic)
		cancel()
		if err == nil {
			ready.Store(true)
			break
		}
		slog.Warn("Talent Kafka metadata unavailable")
		if !pause(ctx, 5*time.Second) {
			return
		}
	}
	for ctx.Err() == nil {
		fetch, cancel := context.WithTimeout(ctx, 25*time.Second)
		message, err := reader.FetchMessage(fetch)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			probe, stop := context.WithTimeout(ctx, 4*time.Second)
			_, err = bus.dialer.LookupPartitions(probe, "tcp", bus.brokers[0], topic)
			stop()
			ready.Store(err == nil)
			continue
		}
		if err != nil {
			ready.Store(false)
			if ctx.Err() == nil {
				slog.Warn("Talent Kafka fetch failed")
			}
			pause(ctx, time.Second)
			continue
		}
		delay := time.Second
		for ctx.Err() == nil {
			operation, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = a.applyEvent(operation, message)
			if err == nil {
				err = reader.CommitMessages(operation, message)
			}
			cancel()
			ready.Store(err == nil)
			if err == nil || ctx.Err() != nil {
				break
			}
			slog.Warn("Talent Kafka event awaiting retry", "partition", message.Partition, "offset", message.Offset, "invalid_event", errors.Is(err, errInput))
			if !pause(ctx, delay) {
				break
			}
			delay = min(30*time.Second, 2*delay)
		}
	}
}

func (a *app) syncSnapshots(ctx context.Context, bus *eventBus) {
	for ctx.Err() == nil {
		err := a.syncSnapshot(ctx, "departments")
		if err == nil {
			err = a.syncSnapshot(ctx, "personnel")
		}
		delay := time.Hour
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Talent Employee snapshot incomplete")
			}
			delay = 10 * time.Second
		} else {
			bus.snapshot.Store(true)
		}
		pause(ctx, delay)
	}
}

func (a *app) syncSnapshot(ctx context.Context, kind string) error {
	for cursor := ""; ; {
		next, err := a.snapshotPage(ctx, kind, cursor)
		if err != nil || next == "" {
			return err
		}
		cursor = next
	}
}

func (a *app) snapshotPage(ctx context.Context, kind, cursor string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	resp, err := a.employeeRequest(ctx, http.MethodGet, "/internal/v1/talent/snapshot/"+kind+"?after="+cursor, nil, "", "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", errors.New("Employee snapshot unavailable")
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	var last string
	switch kind {
	case "departments":
		var page []department
		if err := decoder.Decode(&page); err != nil {
			return "", err
		}
		for _, d := range page {
			if err := putDepartment(ctx, tx, d); err != nil {
				return "", err
			}
			last = d.ID
		}
	case "personnel":
		var page []personnel
		if err := decoder.Decode(&page); err != nil {
			return "", err
		}
		for _, p := range page {
			if err := putPersonnel(ctx, tx, p); err != nil {
				return "", err
			}
			last = p.ID
		}
	}
	if last != "" && last <= cursor {
		return "", errors.New("non-advancing Employee cursor")
	}
	return last, tx.Commit(ctx)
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
	writer := &kafka.Writer{Addr: kafka.TCP(bus.brokers...), Topic: talentTopic, Transport: bus.transport,
		Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll, WriteTimeout: 5 * time.Second, MaxAttempts: 1}
	defer writer.Close()
	for ctx.Err() == nil {
		err := a.publish(ctx, writer)
		if err == nil {
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("Talent outbox publication pending")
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
