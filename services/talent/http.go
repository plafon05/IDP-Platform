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
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"idp-platform/talent/internal/infrastructure/lms"
	"idp-platform/talent/internal/infrastructure/postgres"
)

type app struct {
	db             *pgxpool.Pool
	lms            *lms.Client
	lmsConfigError bool
	gatewayKey     *rsa.PublicKey
	employee       *http.Client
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
	return &app{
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
	case errors.Is(err, errInput):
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
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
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
	ActorName      string `json:"actor_name"`
	ActorID        string `json:"actor_id"`
	Revision       int64  `json:"revision"`
	IsHR           bool   `json:"is_hr"`
	ReserveActive  bool   `json:"reserve_active"`
	CanReserve     bool   `json:"can_reserve"`
	CanReadReserve bool   `json:"can_read_reserve"`
	IsManager      bool   `json:"is_manager"`
	CatalogAdmin   bool   `json:"catalog_admin"`
	CanSelf        bool   `json:"can_self"`
	CanAssess      bool   `json:"can_assess"`
}

func (a *app) employeeRequest(ctx context.Context, method, path string, payload []byte, assertion, requestID string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://employee:8080"+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("TALENT_EMPLOYEE_TOKEN"))
	if assertion != "" {
		req.Header.Set("X-Actor-Assertion", assertion)
		req.Header.Set("X-Request-ID", requestID)
		req.Header.Set("Content-Type", "application/json")
	}
	return a.employee.Do(req)
}

func (a *app) scope(r *http.Request) (access, error) {
	var allowed access
	delegated := strings.HasPrefix(r.URL.Path, "/internal/v1/development/people/")
	audience := "talent"
	credential := "TALENT_GATEWAY_TOKEN"
	if delegated {
		audience = "development-plan"
		credential = "DEVELOPMENT_TALENT_TOKEN"
	}
	if !serviceToken(r, credential) {
		return allowed, errAuth
	}
	assertion := r.Header.Get("X-Actor-Assertion")
	token, err := jwt.Parse(assertion, func(_ *jwt.Token) (any, error) { return a.gatewayKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience(audience), jwt.WithExpirationRequired())
	if err != nil {
		return allowed, errAuth
	}
	claims := token.Claims.(jwt.MapClaims)
	if claims["request_id"] != r.Header.Get("X-Request-ID") {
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
	resp, err := a.employeeRequest(r.Context(), http.MethodPost, "/internal/v1/auth/scope", data, assertion, r.Header.Get("X-Request-ID"))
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

func (a *app) register(mux *http.ServeMux) {
	const api = "/api/v1/talent/"
	a.registerTesting(mux, api)
	a.registerReserve(mux, api)
	mux.HandleFunc("GET /internal/v1/analytics/events", a.analyticsEvents)
	mux.HandleFunc("GET "+api+"people/{employee}/recommendations", a.protected(false, a.recommendations))
	mux.HandleFunc("GET "+api+"people/{employee}/learning-results", a.protected(false, a.personLearning))
	mux.HandleFunc("GET "+api+"learning/courses", a.protected(false, a.learningCatalog))
	mux.HandleFunc("PUT "+api+"learning/employee-mappings/{id}", a.protected(true, a.learningMapping))
	mux.HandleFunc("PUT "+api+"learning/course-mappings", a.protected(true, a.learningCourseMapping))
	mux.HandleFunc("GET "+api+"program-catalog", a.protected(false, a.programCatalog))
	mux.HandleFunc("GET /internal/v1/development/people/{employee}/basis", a.protected(false, a.developmentBasis))
	mux.HandleFunc("GET "+api+"catalog", a.protected(false, a.catalog))
	mux.HandleFunc("POST "+api+"groups", a.protected(true, a.saveGroup))
	mux.HandleFunc("PUT "+api+"groups/{id}", a.protected(true, a.saveGroup))
	mux.HandleFunc("POST "+api+"competencies", a.protected(true, a.saveCompetency))
	mux.HandleFunc("PUT "+api+"competencies/{id}", a.protected(true, a.saveCompetency))
	mux.HandleFunc("POST "+api+"position-profiles", a.protected(true, a.saveProfile))
	mux.HandleFunc("POST "+api+"position-profiles/{id}/versions", a.protected(true, a.saveProfile))
	mux.HandleFunc("GET "+api+"position-profiles/{id}/versions", a.protected(false, a.profileVersions))
	mux.HandleFunc("GET "+api+"position-profiles/{id}/versions/{version}", a.protected(false, a.profileVersions))
	mux.HandleFunc("PUT "+api+"transitions/{from}/{to}", a.protected(true, a.saveTransition))
	mux.HandleFunc("DELETE "+api+"transitions/{from}/{to}", a.protected(true, a.saveTransition))
	mux.HandleFunc("GET "+api+"people/{employee}", a.protected(false, a.talentProfile))
	mux.HandleFunc("GET "+api+"people/{employee}/history", a.protected(false, a.history))
	mux.HandleFunc("POST "+api+"people/{employee}/assessments", a.protected(false, a.assess))
	mux.HandleFunc("POST "+api+"people/{employee}/assessments/{assessment}/decision", a.protected(false, a.decide))
	mux.HandleFunc("PUT "+api+"people/{employee}/career-goal", a.protected(false, a.saveGoal))
	mux.HandleFunc("GET "+api+"people/{employee}/career-goals", a.protected(false, a.careerGoalHistory))
	mux.HandleFunc("GET /internal/v1/position-profiles/{id}", a.profileExists)
}

func pathVersion(value string) (int, bool) {
	version, err := strconv.ParseInt(value, 10, 32)
	return int(version), err == nil && version > 0
}

func (a *app) profileExists(w http.ResponseWriter, r *http.Request) {
	if !serviceToken(r, "EMPLOYEE_TALENT_TOKEN") {
		problem(w, r, errAuth)
		return
	}
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if _, err := postgres.New(a.db).RequirePositionProfile(ctx, id); err != nil {
		problem(w, r, err)
		return
	}
	w.WriteHeader(204)
}
