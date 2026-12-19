package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp-platform/kafkaconsumer"
	"idp-platform/talent/internal/infrastructure/postgres"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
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
	store, err := kafkaconsumer.NewStore(pool, "")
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

	a, err := newApp(pool)
	if err != nil {
		logger.Error("invalid Talent trust configuration")
		os.Exit(1)
	}
	a.lms, err = configuredLMS()
	if err != nil {
		logger.Error("invalid LMS configuration")
		a.lmsConfigError = true
	}
	mux := http.NewServeMux()
	a.register(mux)
	bus, err := newEventBus()
	if err != nil {
		logger.Error("invalid Kafka configuration")
		os.Exit(1)
	}
	personnel := a.stream(bus, store, policy, personnelTopic, "talent-v1")
	development := a.stream(bus, store, policy, "development.events.v1", "talent-development-v1")
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		state, err := postgres.New(pool).MigrationState(ctx)
		if err != nil || state.Dirty || state.Version != 12 || !bus.snapshot.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"code": "NOT_READY", "message": "Required Talent dependency unavailable", "correlation_id": r.Header.Get("X-Request-ID")})
			return
		}
		if !personnel.Ready(ctx) || !development.Ready(ctx) {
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
	server := &http.Server{Addr: ":8080", Handler: correlation(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ReadTimeout: 12 * time.Second, WriteTimeout: 12 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.runWorkers(ctx, bus, personnel, development)
	}()
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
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
		stop()
		<-done
		os.Exit(1)
	}
	stop()
	<-shutdownDone
	<-done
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
		if serviceToken(r, "TALENT_GATEWAY_TOKEN") || serviceToken(r, "DEVELOPMENT_TALENT_TOKEN") {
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
