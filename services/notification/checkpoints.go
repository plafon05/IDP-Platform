package main

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
)

func checkpointID(value string) bool {
	var id pgtype.UUID
	return len(value) == 36 && id.Scan(value) == nil && id.Valid
}

func applyCheckpoint(ctx context.Context, db *pgxpool.Pool, message kafka.Message) error {
	var event struct {
		ID        string `json:"event_id"`
		Aggregate string `json:"aggregate_id"`
		Type      string `json:"event_type"`
		Version   int    `json:"schema_version"`
		Payload   struct {
			Plan       string    `json:"plan_id"`
			Checkpoint string    `json:"checkpoint_id"`
			Employee   string    `json:"employee_id"`
			Manager    *string   `json:"manager_id"`
			Reached    time.Time `json:"reached_at"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(message.Value, &event); err != nil {
		return errors.New("invalid Development event")
	}
	if event.Type != "development.checkpoint_reached.v1" {
		return nil
	}
	v := event.Payload
	if !checkpointID(event.ID) || event.Aggregate != v.Checkpoint || string(message.Key) != v.Checkpoint || event.Version != 1 ||
		!checkpointID(v.Checkpoint) || !checkpointID(v.Plan) || !checkpointID(v.Employee) || v.Reached.IsZero() ||
		v.Manager != nil && !checkpointID(*v.Manager) {
		return errors.New("invalid checkpoint event")
	}
	_, err := db.Exec(ctx, `INSERT INTO checkpoint_notices(recipient_id,event_id,checkpoint_id,plan_id,reached_at)
 SELECT DISTINCT recipient,$1::uuid,$2::uuid,$3::uuid,$4::timestamptz
 FROM unnest(ARRAY[$5::uuid,$6::uuid]) AS recipients(recipient) WHERE recipient IS NOT NULL
 ON CONFLICT DO NOTHING`, event.ID, v.Checkpoint, v.Plan, v.Reached, v.Employee, v.Manager)
	return err
}

func consumeCheckpoints(ctx context.Context, db *pgxpool.Pool) {
	reader := kafka.NewReader(kafka.ReaderConfig{Dialer: &kafka.Dialer{Timeout: 5 * time.Second,
		SASLMechanism: plain.Mechanism{Username: "notification", Password: os.Getenv("KAFKA_PASSWORD")}},
		Brokers: strings.Split(os.Getenv("KAFKA_BROKERS"), ","), Topic: "development.events.v1",
		GroupID: "notification-checkpoints-v1", StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second})
	defer reader.Close()
	retry := func() {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	for ctx.Err() == nil {
		message, err := reader.FetchMessage(ctx)
		if err != nil {
			retry()
			continue
		}
		for ctx.Err() == nil {
			operation, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = applyCheckpoint(operation, db, message)
			if err == nil {
				err = reader.CommitMessages(operation, message)
			}
			cancel()
			if err == nil {
				break
			}
			if ctx.Err() == nil {
				slog.Warn("Checkpoint notice awaiting retry", "partition", message.Partition, "offset", message.Offset)
			}
			retry()
		}
	}
}

func checkpointNotices(db *pgxpool.Pool, key *rsa.PublicKey) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		fail := func(status int, code string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "message": http.StatusText(status), "correlation_id": r.Header.Get("X-Request-ID")})
		}
		token, err := jwt.Parse(r.Header.Get("X-Actor-Assertion"), func(*jwt.Token) (any, error) { return key, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience("notification"), jwt.WithExpirationRequired())
		secret := os.Getenv("INTERNAL_SERVICE_TOKEN")
		if err != nil || secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) != 1 {
			fail(401, "UNAUTHORIZED")
			return
		}
		claims := token.Claims.(jwt.MapClaims)
		employee, _ := claims["employee_id"].(string)
		if !checkpointID(employee) || claims["request_id"] != r.Header.Get("X-Request-ID") {
			fail(401, "UNAUTHORIZED")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		var data json.RawMessage
		err = db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(items) ORDER BY reached_at DESC,checkpoint_id),'[]') FROM (
 SELECT plan_id::text,checkpoint_id::text,reached_at FROM checkpoint_notices WHERE recipient_id=$1
 ORDER BY reached_at DESC,checkpoint_id LIMIT 50) items`, employee).Scan(&data)
		if err != nil {
			fail(503, "UNAVAILABLE")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(data)
	}
}
