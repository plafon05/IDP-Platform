package main

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"idp-platform/kafkaconsumer"
	"net/http"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
)

func checkpointID(value string) bool {
	var id pgtype.UUID
	return len(value) == 36 && id.Scan(value) == nil && id.Valid
}

func applyCheckpoint(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	var event struct {
		ID        string          `json:"event_id"`
		Aggregate string          `json:"aggregate_id"`
		Type      string          `json:"event_type"`
		Version   int             `json:"schema_version"`
		Payload   json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(message.Value, &event) != nil || event.Type == "" {
		return kafkaconsumer.ErrInvalid
	}
	const reached = "development.checkpoint_reached.v1"
	if event.Type != reached {
		return kafkaconsumer.CheckVersion(event.Type, reached)
	}
	var v struct {
		Plan       string    `json:"plan_id"`
		Checkpoint string    `json:"checkpoint_id"`
		Employee   string    `json:"employee_id"`
		Manager    *string   `json:"manager_id"`
		Reached    time.Time `json:"reached_at"`
	}
	if json.Unmarshal(event.Payload, &v) != nil || !checkpointID(event.ID) || event.Aggregate != v.Checkpoint ||
		string(message.Key) != v.Checkpoint || event.Version != 1 || !checkpointID(v.Checkpoint) || !checkpointID(v.Plan) ||
		!checkpointID(v.Employee) || v.Reached.IsZero() || v.Manager != nil && !checkpointID(*v.Manager) {
		return kafkaconsumer.ErrInvalid
	}
	_, err := tx.Exec(ctx, `INSERT INTO checkpoint_notices(recipient_id,event_id,checkpoint_id,plan_id,reached_at)
 SELECT DISTINCT recipient,$1::uuid,$2::uuid,$3::uuid,$4::timestamptz
 FROM unnest(ARRAY[$5::uuid,$6::uuid]) AS recipients(recipient) WHERE recipient IS NOT NULL
 ON CONFLICT DO NOTHING`, event.ID, v.Checkpoint, v.Plan, v.Reached, v.Employee, v.Manager)
	return err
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
