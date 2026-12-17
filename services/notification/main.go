package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
	"idp-platform/kafkaconsumer"
	"idp-platform/notification/internal/infrastructure/postgres"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	name := os.Getenv("SERVICE_NAME")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("service", name)
	slog.SetDefault(logger)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	cancel()
	if err != nil {
		logger.Error("invalid database configuration")
		os.Exit(1)
	}
	defer pool.Close()
	store, err := kafkaconsumer.NewStore(pool, os.Getenv("KAFKA_MAIL_QUARANTINE_KEY"))
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "kafka-quarantine" {
		operation, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if err = store.Operator(operation, os.Args[2:], os.Stdin, os.Stdout); err != nil {
			logger.Error(err.Error())
			os.Exit(1)
		}
		return
	}
	policy, err := kafkaconsumer.ConfiguredPolicy()
	if err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}

	pem, err := os.ReadFile("/keys/gateway.pub")
	if err != nil {
		logger.Error("Notification trust configuration unavailable")
		os.Exit(1)
	}
	key, err := jwt.ParseRSAPublicKeyFromPEM(pem)
	if err != nil {
		logger.Error("invalid Notification trust configuration")
		os.Exit(1)
	}
	if os.Getenv("KAFKA_MAIL_QUARANTINE_KEY") == "" {
		logger.Error("missing Kafka mail quarantine key")
		os.Exit(1)
	}
	brokers := strings.Split(os.Getenv("KAFKA_BROKERS"), ",")
	dialer := &kafka.Dialer{Timeout: 5 * time.Second, SASLMechanism: plain.Mechanism{Username: "notification", Password: os.Getenv("KAFKA_PASSWORD")}}
	mail := &kafkaconsumer.Stream{Store: store, Policy: policy, Apply: applyMail,
		Reader: kafka.ReaderConfig{Brokers: brokers, Dialer: dialer, Topic: kafkaconsumer.MailTopic, GroupID: "notification-auth-mail-v1",
			StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second}}
	points := &kafkaconsumer.Stream{Store: store, Policy: policy, Apply: applyNotice,
		Reader: kafka.ReaderConfig{Brokers: brokers, Dialer: dialer, Topic: "development.events.v1", GroupID: "notification-checkpoints-v1",
			StartOffset: kafka.FirstOffset, MaxBytes: 1e6, MaxWait: time.Second}}
	talent := &kafkaconsumer.Stream{Store: store, Policy: policy, Apply: applyNotice,
		Reader: kafka.ReaderConfig{Brokers: brokers, Dialer: dialer, Topic: "talent.events.v1", GroupID: "notification-talent-v1", StartOffset: kafka.LastOffset, MaxBytes: 1e6, MaxWait: time.Second}}
	deliveryConfig, err := loadDeliveryPolicy()
	if err != nil {
		logger.Error("invalid SMTP retry configuration")
		os.Exit(1)
	}
	inboxAPI := &inbox{db: pool, key: key, signals: make(map[string]*inboxSignal), slots: make(chan struct{}, 200)}
	mux := http.NewServeMux()
	inboxAPI.register(mux)
	mux.HandleFunc("GET /api/v1/notifications/checkpoints", checkpointNotices(pool, key))
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		state, err := postgres.New(pool).MigrationState(ctx)
		if err != nil || state.Dirty || state.Version != 5 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"code": "NOT_READY", "message": "Database migration unavailable", "correlation_id": r.Header.Get("X-Request-ID")})
			return
		}
		if !mail.Ready(ctx) || !points.Ready(ctx) || !talent.Ready(ctx) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"code": "KAFKA_CONSUMER_UNAVAILABLE", "message": "Kafka consumption unavailable or awaiting quarantine resolution", "correlation_id": r.Header.Get("X-Request-ID")})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"code": "NOT_FOUND", "message": "Resource not found", "correlation_id": r.Header.Get("X-Request-ID")})
	})
	server := &http.Server{Addr: ":8080", Handler: correlation(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var workers sync.WaitGroup
	workers.Add(5)
	go func() { defer workers.Done(); inboxAPI.listen(ctx) }()
	go func() { defer workers.Done(); talent.Run(ctx) }()
	go func() { defer workers.Done(); points.Run(ctx) }()
	go func() { defer workers.Done(); mail.Run(ctx) }()
	go func() { defer workers.Done(); delivery(ctx, pool, deliveryConfig) }()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown failed", "error", err)
		}
	}()
	logger.Info("starting")
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
	workers.Wait()
}

// correlation creates a server-owned request identifier for every response.
func correlation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var value [16]byte
		if _, err := rand.Read(value[:]); err != nil {
			http.Error(w, "request initialization failed", http.StatusInternalServerError)
			return
		}
		value[6] = (value[6] & 0x0f) | 0x40
		value[8] = (value[8] & 0x3f) | 0x80
		id := fmt.Sprintf("%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
		if secret := os.Getenv("INTERNAL_SERVICE_TOKEN"); secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(r.Header.Get("X-Service-Token"))) == 1 {
			if incoming := r.Header.Get("X-Request-ID"); len(incoming) == 36 {
				if _, err := hex.DecodeString(strings.ReplaceAll(incoming, "-", "")); err == nil {
					id = incoming
				}
			}
		}
		r.Header.Set("X-Request-ID", id)
		w.Header().Set("X-Request-ID", id)
		started := time.Now()
		next.ServeHTTP(w, r)
		slog.Info("http request", "method", r.Method, "route", r.Pattern, "correlation_id", id, "duration_ms", time.Since(started).Milliseconds())
	})
}
