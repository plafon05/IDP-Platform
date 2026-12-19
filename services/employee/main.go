package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp-platform/employee/internal/domain"
	"idp-platform/employee/internal/infrastructure/postgres"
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
	keyData, err := os.ReadFile("/keys/employee.pem")
	if err != nil {
		logger.Error("employee signing key unavailable")
		os.Exit(1)
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM(keyData)
	if err != nil {
		logger.Error("employee signing key invalid")
		os.Exit(1)
	}
	publicData, err := os.ReadFile("/keys/gateway.pub")
	if err != nil {
		logger.Error("gateway key unavailable")
		os.Exit(1)
	}
	public, err := jwt.ParseRSAPublicKeyFromPEM(publicData)
	if err != nil {
		logger.Error("gateway key invalid")
		os.Exit(1)
	}
	dummy, err := domain.HashPassword("dummy-secret-for-timing")
	if err != nil {
		logger.Error("password initialization failed")
		os.Exit(1)
	}
	ttl, err := localLifetimes()
	if err != nil {
		logger.Error("invalid token lifetime configuration")
		os.Exit(1)
	}
	keyID := os.Getenv("LOCAL_KEY_ID")
	if keyID == "" {
		keyID = "local-v1"
	}
	verification := map[string]*rsa.PublicKey{keyID: &key.PublicKey}
	if previousID := os.Getenv("PREVIOUS_KEY_ID"); previousID != "" {
		data, readErr := os.ReadFile("/keys/employee-previous.pub")
		if readErr != nil {
			logger.Error("previous verification key unavailable")
			os.Exit(1)
		}
		previous, parseErr := jwt.ParseRSAPublicKeyFromPEM(data)
		if parseErr != nil || previousID == keyID {
			logger.Error("previous verification key invalid")
			os.Exit(1)
		}
		verification[previousID] = previous
	}
	application := &app{keyID: keyID, verificationKeys: verification, ttl: ttl, db: pool, key: key, gatewayKey: public, origin: os.Getenv("PUBLIC_ORIGIN"), secret: os.Getenv("INTERNAL_SERVICE_TOKEN"), dummyHash: dummy, profileExists: checkTalentProfile}
	if len(os.Args) > 1 && os.Args[1] == "bootstrap" {
		if err = application.bootstrap(context.Background(), os.Getenv("BOOTSTRAP_HR_EMAIL"), os.Getenv("BOOTSTRAP_HR_NAME")); err != nil {
			logger.Error("bootstrap failed", "error", err)
			os.Exit(1)
		}
		logger.Info("bootstrap activation queued")
		return
	}
	application.avatars, err = avatarStorage()
	if err != nil {
		logger.Error("invalid avatar storage configuration")
		os.Exit(1)
	}
	integration, err := configureHRIS(application)
	if err != nil {
		logger.Error("invalid HRIS configuration")
		os.Exit(1)
	}
	application.hris = integration
	mux := http.NewServeMux()
	application.register(mux)
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": name})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		state, err := postgres.New(pool).MigrationState(ctx)
		if err != nil || state.Dirty || state.Version != 7 {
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
	importDone := make(chan struct{})
	go func() { defer close(importDone); integration.poll(ctx) }()
	avatarDone := make(chan struct{})
	go func() { defer close(avatarDone); application.cleanAvatars(ctx) }()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); application.relay(ctx) }()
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
	<-workerDone
	<-importDone
	<-avatarDone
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
		if secret := os.Getenv("INTERNAL_SERVICE_TOKEN"); talentService(r) || developmentService(r) || secret != "" && subtle.ConstantTimeCompare([]byte(secret), []byte(r.Header.Get("X-Service-Token"))) == 1 {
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
