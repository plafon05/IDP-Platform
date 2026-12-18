package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"

	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"idp-platform/development-plan/internal/domain"
)

type app struct {
	db         *pgxpool.Pool
	storage    *minio.Client
	gatewayKey *rsa.PublicKey
	employee   *http.Client
}

func newApp(db *pgxpool.Pool) (*app, error) {
	pem, err := os.ReadFile("/keys/gateway.pub")
	if err != nil {
		return nil, err
	}
	key, err := jwt.ParseRSAPublicKeyFromPEM(pem)
	if err != nil {
		return nil, err
	}
	storage, err := minio.New("minio:9000", &minio.Options{Creds: credentials.NewStaticV4(os.Getenv("DEVELOPMENT_MINIO_USER"), os.Getenv("DEVELOPMENT_MINIO_PASSWORD"), ""), Region: "us-east-1"})
	if err != nil {
		return nil, err
	}
	return &app{storage: storage,
		db: db, gatewayKey: key,
		employee: &http.Client{
			Timeout: 4 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

var (
	errInput      = errors.New("invalid input")
	errForbidden  = errors.New("forbidden")
	errAuth       = errors.New("unauthorized")
	errConflict   = errors.New("version conflict")
	errProjection = errors.New("employee projection is behind")
)

func respond(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, code := 503, "UNAVAILABLE"
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errInput), errors.Is(err, domain.ErrInput):
		status, code = 400, "INVALID_INPUT"
	case errors.Is(err, errAuth):
		status, code = 401, "UNAUTHORIZED"
	case errors.Is(err, errForbidden):
		status, code = 403, "FORBIDDEN"
	case errors.Is(err, pgx.ErrNoRows):
		status, code = 404, "NOT_FOUND"
	case errors.Is(err, errProjection):
		status, code = 409, "PROJECTION_PENDING"
	case errors.Is(err, errConflict):
		status, code = 409, "VERSION_CONFLICT"
	case errors.As(err, &pgErr):
		switch pgErr.Code {
		case "23505", "40001", "40P01":
			status, code = 409, "CONFLICT"
		case "23503", "23514", "22021", "22P02":
			status, code = 400, "INVALID_INPUT"
		}
	}
	if status == 503 {
		slog.Warn("Talent request unavailable", "route", r.Pattern, "correlation_id", r.Header.Get("X-Request-ID"))
	}
	respond(w, status, map[string]string{"code": code, "message": http.StatusText(status), "correlation_id": r.Header.Get("X-Request-ID")})
}

func input(w http.ResponseWriter, r *http.Request, value any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(value) != nil || decoder.Decode(new(any)) != io.EOF {
		problem(w, r, errInput)
		return false
	}
	return true
}

func uuid(value string) bool {
	var id pgtype.UUID
	return len(value) == 36 && id.Scan(value) == nil && id.Valid
}

func textValid(value string, maxLength int) bool {
	return strings.TrimSpace(value) != "" && len([]rune(value)) <= maxLength && !strings.ContainsRune(value, 0)
}

func serviceToken(r *http.Request, key string) bool {
	secret := os.Getenv(key)
	return secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) == 1
}

type access struct {
	ActorID      string `json:"actor_id"`
	Revision     int64  `json:"revision"`
	CatalogAdmin bool   `json:"catalog_admin"`
	IsManager    bool   `json:"is_manager"`
	CanSelf      bool   `json:"can_self"`
	CanAssess    bool   `json:"can_assess"`
}

func (a *app) employeeRequest(ctx context.Context, method, path string, payload []byte, assertion, requestID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://employee:8080"+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("DEVELOPMENT_EMPLOYEE_TOKEN"))
	if assertion != "" {
		req.Header.Set("X-Actor-Assertion", assertion)
		req.Header.Set("X-Request-ID", requestID)
		req.Header.Set("Content-Type", "application/json")
	}
	return a.employee.Do(req)
}

func (a *app) scope(r *http.Request) (access, error) {
	return a.scopeWithCredential(r, "DEVELOPMENT_GATEWAY_TOKEN", "")
}
func (a *app) scopeWithCredential(r *http.Request, credential, requiredScope string) (access, error) {
	var allowed access
	if !serviceToken(r, credential) {
		return allowed, errAuth
	}
	assertion := r.Header.Get("X-Actor-Assertion")
	token, err := jwt.Parse(assertion, func(_ *jwt.Token) (any, error) { return a.gatewayKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience("development-plan"), jwt.WithExpirationRequired())
	if err != nil {
		return allowed, errAuth
	}
	claims := token.Claims.(jwt.MapClaims)
	scope := claims["scope"]
	if claims["request_id"] != r.Header.Get("X-Request-ID") ||
		requiredScope == "" && scope != nil || requiredScope != "" && scope != requiredScope {
		return allowed, errAuth
	}
	data := []byte("{}")
	target := r.PathValue("employee")
	if target != "" {
		if !uuid(target) {
			return allowed, errInput
		}
		data, err = json.Marshal(map[string]string{"employee_id": strings.ToLower(target)})
		if err != nil {
			return allowed, err
		}
	}
	resp, err := a.employeeRequest(r.Context(), http.MethodPost, "/internal/v1/development/scope", data, assertion, r.Header.Get("X-Request-ID"))
	if err != nil {
		return allowed, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200:
		err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&allowed)
		if err == nil && (!uuid(allowed.ActorID) || claims["employee_id"] != allowed.ActorID || target != "" && allowed.Revision < 1) {
			err = errors.New("invalid Employee scope")
		}
		return allowed, err
	case 401:
		return allowed, errAuth
	case 403:
		return allowed, errForbidden
	default:
		return allowed, errors.New("Employee scope unavailable")
	}
}

type talentHandler func(http.ResponseWriter, *http.Request, access)

func (a *app) protected(admin bool, handler talentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		defer cancel()
		r = r.WithContext(ctx)
		allowed, err := a.scope(r)
		if err == nil && admin && !allowed.CatalogAdmin {
			err = errForbidden
		}
		if err != nil {
			problem(w, r, err)
			return
		}
		handler(w, r, allowed)
	}
}
