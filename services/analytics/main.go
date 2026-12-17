package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp-platform/analytics/internal/infrastructure/postgres"
	"idp-platform/kafkaconsumer"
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
	store, err := kafkaconsumer.NewStore(pool, "")
	if err != nil {
		logger.Error("invalid Analytics quarantine configuration")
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
	if err != nil || os.Getenv("KAFKA_PASSWORD") == "" || os.Getenv("KAFKA_BROKERS") == "" {
		logger.Error("invalid Analytics worker configuration")
		os.Exit(1)
	}
	for _, source := range []string{"employee", "talent", "development"} {
		if os.Getenv(analyticsCredential(source)) == "" {
			logger.Error("missing Analytics source credential", "source", source)
			os.Exit(1)
		}
	}
	a := &app{db: pool, client: &http.Client{Timeout: 8 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
	a.reports, err = configuredReports()
	if err != nil {
		logger.Error("invalid Analytics report configuration")
		os.Exit(1)
	}
	streams := a.streams(store, policy)
	a.streamReady = func(ctx context.Context) bool {
		for _, stream := range streams {
			if !stream.Ready(ctx) {
				return false
			}
		}
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/analytics/overview", a.readOverview)
	a.registerReports(mux)
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		state, err := postgres.New(pool).MigrationState(ctx)
		var seeds int
		if err == nil {
			err = pool.QueryRow(ctx, "SELECT count(*) FROM analytics_sources WHERE seeded_at IS NOT NULL").Scan(&seeds)
		}
		var code, message string
		switch {
		case err != nil || state.Dirty || state.Version != 3:
			code, message = "NOT_READY", "Database or migration unavailable"
		case seeds != 3:
			code, message = "INITIAL_SYNC_PENDING", "Source history is being initialized"
		case !a.streamReady(ctx):
			code, message = "KAFKA_CONSUMER_UNAVAILABLE", "Kafka consumption unavailable or awaiting quarantine resolution"
		}
		if code != "" {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": code, "message": message, "correlation_id": r.Header.Get("X-Request-ID")})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"code": "NOT_FOUND", "message": "Resource not found", "correlation_id": r.Header.Get("X-Request-ID")})
	})
	server := &http.Server{Addr: ":8080", Handler: correlation(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 60 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var running sync.WaitGroup
	running.Add(1)
	go func() { defer running.Done(); a.reportWorkers(ctx) }()
	for _, stream := range streams {
		running.Add(1)
		go func() { defer running.Done(); stream.Run(ctx) }()
	}
	for _, source := range []string{"employee", "talent", "development"} {
		running.Add(1)
		go func() { defer running.Done(); a.seed(ctx, source) }()
	}
	stoppedHTTP := make(chan struct{})
	go func() {
		defer close(stoppedHTTP)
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
	stop()
	running.Wait()
	<-stoppedHTTP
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
