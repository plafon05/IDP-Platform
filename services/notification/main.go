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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/notifications/checkpoints", checkpointNotices(pool, key))
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		state, err := postgres.New(pool).MigrationState(ctx)
		if err != nil || state.Dirty || state.Version != 3 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			json.NewEncoder(w).Encode(map[string]string{"code": "NOT_READY", "message": "Database migration unavailable", "correlation_id": r.Header.Get("X-Request-ID")})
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
	workers.Add(3)
	go func() { defer workers.Done(); consumeCheckpoints(ctx, pool) }()
	go func() { defer workers.Done(); consumeMail(ctx, pool) }()
	go func() { defer workers.Done(); delivery(ctx, pool) }()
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
