package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/mail"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/minio/minio-go/v7"
	"idp-platform/employee/internal/domain"
)

type identity struct {
	External     *externalIdentity `json:"-"`
	AccountID    string            `json:"account_id"`
	EmployeeID   string            `json:"employee_id"`
	SessionID    string            `json:"session_id"`
	Name         string            `json:"full_name"`
	Email        string            `json:"email"`
	Roles        []string          `json:"roles"`
	HRDepartment *string           `json:"hr_department_id"`
	Revision     int64             `json:"auth_revision"`
}
type app struct {
	avatars          *minio.Client
	keyID            string
	verificationKeys map[string]*rsa.PublicKey
	ttl              lifetimes
	db               *pgxpool.Pool
	key              *rsa.PrivateKey
	gatewayKey       *rsa.PublicKey
	origin           string
	secret           string
	dummyHash        string
	hris             *HRISImportService
	profileExists    func(context.Context, string) (bool, error)
}

func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func digest(value string) string { b := sha256.Sum256([]byte(value)); return hex.EncodeToString(b[:]) }
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func fail(w http.ResponseWriter, r *http.Request, status int, code string) {
	writeJSON(w, status, map[string]string{"code": code, "message": http.StatusText(status), "correlation_id": r.Header.Get("X-Request-ID")})
}
func decode(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil {
		fail(w, r, 400, "INVALID_INPUT")
		return false
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		fail(w, r, 400, "INVALID_INPUT")
		return false
	}
	return true
}
func (a *app) service(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(a.secret)) == 1 && a.secret != ""
}
func (a *app) load(ctx context.Context, sub, sid string) (identity, error) {
	var i identity
	err := a.db.QueryRow(ctx, `SELECT a.id::text,e.id::text,e.full_name,a.email,e.revision
 FROM accounts a JOIN employees e ON e.id=a.employee_id JOIN sessions s ON s.account_id=a.id
 WHERE a.id=$1 AND s.id=$2 AND NOT s.revoked AND s.absolute_expires_at>now() AND e.active AND e.hris_employed AND a.confirmed`, sub, sid).Scan(&i.AccountID, &i.EmployeeID, &i.Name, &i.Email, &i.Revision)
	if err != nil {
		return i, err
	}
	i.SessionID = sid
	return a.loadRoles(ctx, i)
}

func (a *app) loadRoles(ctx context.Context, i identity) (identity, error) {
	i.Roles = []string{}
	rows, err := a.db.Query(ctx, "SELECT role,department_id::text FROM role_assignments WHERE account_id=$1", i.AccountID)
	if err != nil {
		return i, err
	}
	defer rows.Close()
	for rows.Next() {
		var role string
		var dep *string
		if err := rows.Scan(&role, &dep); err != nil {
			return i, err
		}
		i.Roles = append(i.Roles, role)
		if role == "hr_admin" {
			i.HRDepartment = dep
		}
	}
	return i, rows.Err()
}
func has(i identity, role string) bool {
	for _, v := range i.Roles {
		if v == role {
			return true
		}
	}
	return false
}

var errActorAssertion = errors.New("invalid actor assertion")

func (a *app) actor(r *http.Request) (identity, error) {
	if !a.service(r) {
		return identity{}, errActorAssertion
	}
	return a.assertedActor(r, "employee")
}

func (a *app) assertedActor(r *http.Request, audience string) (identity, error) {
	t, err := jwt.Parse(r.Header.Get("X-Actor-Assertion"), func(t *jwt.Token) (any, error) { return a.gatewayKey, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience(audience), jwt.WithExpirationRequired())
	if err != nil {
		return identity{}, errActorAssertion
	}
	c := t.Claims.(jwt.MapClaims)
	sub, _ := c["sub"].(string)
	sid, _ := c["sid"].(string)
	if !uuidField(sub) || (!a.oidc() && !uuidField(sid)) {
		return identity{}, errActorAssertion
	}
	if a.oidc() {
		issuer, _ := c["external_issuer"].(string)
		subject, _ := c["external_subject"].(string)
		i, err := a.loadExternal(r.Context(), externalIdentity{Issuer: issuer, Subject: subject})
		if err == nil && i.AccountID != sub {
			return identity{}, pgx.ErrNoRows
		}
		return i, err
	}
	return a.load(r.Context(), sub, sid)
}
func (a *app) protected(fn func(http.ResponseWriter, *http.Request, identity)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		i, err := a.actor(r)
		if err != nil {
			fail(w, r, 401, "UNAUTHORIZED")
			return
		}
		fn(w, r, i)
	}
}
func (a *app) allowed(ctx context.Context, i identity, employeeID string) bool {
	if employeeID == i.EmployeeID {
		return true
	}
	var dep *string
	var manager *string
	if err := a.db.QueryRow(ctx, "SELECT department_id::text,manager_id::text FROM employees WHERE id=$1", employeeID).Scan(&dep, &manager); err != nil {
		return false
	}
	if has(i, "manager") && manager != nil && *manager == i.EmployeeID {
		return true
	}
	return has(i, "hr_admin") && (i.HRDepartment == nil || dep != nil && *dep == *i.HRDepartment)
}
func (a *app) limited(r *http.Request, key string) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if a.service(r) {
		host = r.Header.Get("X-Client-IP")
	}
	for _, k := range []string{"ip:" + host, "account:" + digest(strings.ToLower(key))} {
		var count int
		err := a.db.QueryRow(r.Context(), `INSERT INTO rate_limits(key,count,expires_at) VALUES($1,1,now()+interval '1 minute')
 ON CONFLICT(key) DO UPDATE SET count=CASE WHEN rate_limits.expires_at<now() THEN 1 ELSE rate_limits.count+1 END,
 expires_at=CASE WHEN rate_limits.expires_at<now() THEN now()+interval '1 minute' ELSE rate_limits.expires_at END RETURNING count`, k).Scan(&count)
		if err != nil || count > 10 {
			return true
		}
	}
	return false
}
func validEmail(email string) bool {
	parsed, err := mail.ParseAddress(email)
	return err == nil && parsed.Address == email && len(email) <= 254
}
func (a *app) challenge(ctx context.Context, tx pgx.Tx, account, email, purpose, cid string) error {
	token, err := randomToken()
	if err != nil {
		return err
	}
	expiry := time.Now().Add(a.ttl.reset)
	if purpose == "activate" {
		expiry = time.Now().Add(a.ttl.activation)
	}
	if _, err = tx.Exec(ctx, "UPDATE challenges SET used=true WHERE account_id=$1 AND purpose=$2", account, purpose); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO challenges(hash,account_id,purpose,target_email,expires_at) VALUES($1,$2,$3,$4,$5)", digest(token), account, purpose, email, expiry); err != nil {
		return err
	}
	path := "/" + purpose + "#token=" + token
	payload, err := json.Marshal(map[string]any{"recipient": email, "subject": "IDP Platform — подтверждение аккаунта", "body": "Откройте ссылку: " + a.origin + path, "expires_at": expiry})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,topic,correlation_id,expires_at)
 VALUES(gen_random_uuid(),'employee.auth_mail_requested.v1',$1,1,1,now(),$2,'employee.auth-mail',$3,$4)`, account, payload, cid, expiry)
	return err
}
func (a *app) register(mux *http.ServeMux) {
	mux.HandleFunc("PUT /api/v1/me/avatar", a.protected(a.uploadAvatar))
	mux.HandleFunc("GET /api/v1/employees/{id}/avatar", a.protected(a.downloadAvatar))
	a.registerIntegrations(mux)
	mux.HandleFunc("POST /internal/v1/auth/scope", a.talentScope)
	mux.HandleFunc("GET /internal/v1/talent/reserve-roster", a.reserveRoster)
	mux.HandleFunc("GET /internal/v1/analytics/scope", a.analyticsScope)
	mux.HandleFunc("GET /internal/v1/analytics/events", a.analyticsEvents)
	mux.HandleFunc("GET /internal/v1/talent/manager-scope/{employee}/{manager}", a.ruleManagerScope)
	mux.HandleFunc("POST /internal/v1/development/scope", a.developmentScope)
	mux.HandleFunc("GET /internal/v1/development/targets", a.developmentTargets)
	mux.HandleFunc("GET /internal/v1/development/manager/{employee}", a.checkpointManager)
	mux.HandleFunc("GET /internal/v1/development/hire/{employee}", a.developmentHire)
	mux.HandleFunc("POST /internal/v1/notification/scope", a.notificationScope)
	mux.HandleFunc("GET /internal/v1/notification/recipient/{employee}", a.notificationRecipient)
	mux.HandleFunc("GET /internal/v1/notification/adaptation-admins", a.adaptationAdmins)
	mux.HandleFunc("GET /internal/v1/development/adaptation-target", a.adaptationTarget)
	mux.HandleFunc("GET /internal/v1/talent/snapshot/{kind}", a.talentSnapshot)
	local := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if a.oidc() {
				fail(w, r, 403, "LOCAL_DISABLED")
				return
			}
			handler(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/auth/config", func(w http.ResponseWriter, r *http.Request) {
		zone := os.Getenv("ORGANIZATION_TIMEZONE")
		if zone == "" {
			zone = "UTC"
		}
		config := map[string]string{"mode": "LOCAL", "organization_time_zone": zone}
		if a.oidc() {
			config["mode"] = "OIDC"
			config["authority"] = os.Getenv("OIDC_ISSUER")
			config["client_id"] = os.Getenv("OIDC_CLIENT_ID")
			config["scope"] = os.Getenv("OIDC_SCOPE")
		}
		writeJSON(w, 200, config)
	})
	mux.HandleFunc("GET /.well-known/jwks.json", func(w http.ResponseWriter, r *http.Request) {
		keys := []any{}
		for id, key := range a.verificationKeys {
			keys = append(keys, map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "kid": id, "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes())})
		}
		writeJSON(w, 200, map[string]any{"keys": keys})
	})
	mux.HandleFunc("POST /internal/v1/auth/context", func(w http.ResponseWriter, r *http.Request) {
		if !a.service(r) {
			fail(w, r, 401, "UNAUTHORIZED")
			return
		}
		if a.oidc() {
			a.externalContext(w, r)
			return
		}
		t, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(t *jwt.Token) (any, error) {
			kid, _ := t.Header["kid"].(string)
			key, ok := a.verificationKeys[kid]
			if !ok {
				return nil, errors.New("unknown signing key")
			}
			return key, nil
		}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-employee"), jwt.WithAudience("idp-api"), jwt.WithExpirationRequired())
		if err != nil {
			fail(w, r, 401, "UNAUTHORIZED")
			return
		}
		c := t.Claims.(jwt.MapClaims)
		sub, _ := c["sub"].(string)
		sid, _ := c["sid"].(string)
		i, err := a.load(r.Context(), sub, sid)
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) {
				fail(w, r, 503, "UNAVAILABLE")
				return
			}
			fail(w, r, 401, "UNAUTHORIZED")
			return
		}
		writeJSON(w, 200, i)
	})
	mux.HandleFunc("POST /api/v1/auth/login", local(a.login))
	mux.HandleFunc("POST /api/v1/auth/refresh", local(a.refresh))
	mux.HandleFunc("POST /api/v1/auth/logout", local(a.logout))
	mux.HandleFunc("POST /api/v1/auth/activate", local(a.consume))
	mux.HandleFunc("POST /api/v1/auth/reset", local(a.consume))
	mux.HandleFunc("POST /api/v1/auth/confirm-email", local(a.consume))
	mux.HandleFunc("POST /api/v1/auth/forgot-password", local(a.forgot))
	mux.HandleFunc("GET /api/v1/me", a.protected(func(w http.ResponseWriter, r *http.Request, i identity) { writeJSON(w, 200, i) }))
	mux.HandleFunc("POST /api/v1/me/password", local(a.protected(a.password)))
	mux.HandleFunc("POST /api/v1/me/email", local(a.protected(a.email)))
	mux.HandleFunc("GET /api/v1/employees", a.protected(a.list))
	mux.HandleFunc("POST /api/v1/employees", a.protected(a.create))
	mux.HandleFunc("GET /api/v1/employees/{id}", a.protected(a.get))
	mux.HandleFunc("PUT /api/v1/employees/{id}", a.protected(a.update))
	mux.HandleFunc("GET /api/v1/departments", a.protected(a.departments))
	mux.HandleFunc("POST /api/v1/departments", a.protected(a.department))
	mux.HandleFunc("PUT /api/v1/departments/{id}", a.protected(a.department))
	mux.HandleFunc("GET /api/v1/positions", a.protected(a.positions))
	mux.HandleFunc("POST /api/v1/positions", a.protected(a.savePosition))
	mux.HandleFunc("PUT /api/v1/positions/{id}", a.protected(a.savePosition))
}
func (a *app) issue(w http.ResponseWriter, r *http.Request, tx pgx.Tx, account, sid string) error {
	refresh, err := randomToken()
	if err != nil {
		return err
	}
	if _, err = tx.Exec(r.Context(), "INSERT INTO refresh_tokens(hash,session_id,expires_at) VALUES($1,$2,least($3,(SELECT absolute_expires_at FROM sessions WHERE id=$2)))", digest(refresh), sid, time.Now().Add(a.ttl.refresh)); err != nil {
		return err
	}
	jti, err := randomToken()
	if err != nil {
		return err
	}
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": "idp-employee", "aud": "idp-api", "sub": account, "sid": sid, "jti": jti, "iat": time.Now().Unix(), "exp": time.Now().Add(a.ttl.access).Unix()})
	t.Header["kid"] = a.keyID
	token, err := t.SignedString(a.key)
	if err != nil {
		return err
	}
	if err = tx.Commit(r.Context()); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: "idp_refresh", Value: refresh, Path: "/api/v1/auth", HttpOnly: true, Secure: strings.HasPrefix(a.origin, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: int(a.ttl.refresh.Seconds())})
	writeJSON(w, 200, map[string]string{"access_token": token})
	return nil
}
func (a *app) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.limited(r, in.Email) {
		fail(w, r, 429, "RATE_LIMITED")
		return
	}
	var account, hash string
	err := a.db.QueryRow(r.Context(), `SELECT a.id::text,a.password_hash FROM accounts a JOIN employees e ON e.id=a.employee_id WHERE a.email=$1 AND a.confirmed AND e.active AND e.hris_employed`, strings.ToLower(strings.TrimSpace(in.Email))).Scan(&account, &hash)
	if err != nil {
		_ = domain.VerifyPassword(a.dummyHash, in.Password)
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	if !domain.VerifyPassword(hash, in.Password) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var currentHash string
	if err = tx.QueryRow(r.Context(), "SELECT password_hash FROM accounts WHERE id=$1 FOR UPDATE", account).Scan(&currentHash); err != nil || currentHash != hash {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	var sid string
	if err = tx.QueryRow(r.Context(), "INSERT INTO sessions(account_id,absolute_expires_at) SELECT a.id,$2::timestamptz FROM accounts a JOIN employees e ON e.id=a.employee_id WHERE a.id=$1 AND e.active AND e.hris_employed RETURNING id::text", account, time.Now().Add(a.ttl.absolute)).Scan(&sid); err != nil {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	if err = a.issue(w, r, tx, account, sid); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
	}
}
func (a *app) refresh(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie("idp_refresh")
	if err != nil {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var account, sid string
	var used bool
	var valid bool
	err = tx.QueryRow(r.Context(), `SELECT s.account_id::text,s.id::text,t.used,t.expires_at>now() AND s.absolute_expires_at>now() AND NOT s.revoked AND e.active AND e.hris_employed
 FROM refresh_tokens t JOIN sessions s ON s.id=t.session_id JOIN accounts a ON a.id=s.account_id JOIN employees e ON e.id=a.employee_id
 WHERE t.hash=$1 FOR UPDATE OF t,s`, digest(cookie.Value)).Scan(&account, &sid, &used, &valid)
	if err != nil || !valid {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	if used {
		if _, err = tx.Exec(r.Context(), "UPDATE sessions SET revoked=true WHERE id=$1", sid); err != nil {
			fail(w, r, http.StatusServiceUnavailable, "UNAVAILABLE")
			return
		}
		if err = tx.Commit(r.Context()); err != nil {
			fail(w, r, http.StatusServiceUnavailable, "UNAVAILABLE")
			return
		}
		fail(w, r, http.StatusUnauthorized, "REFRESH_REUSED")
		return
	}
	if _, err = tx.Exec(r.Context(), "UPDATE refresh_tokens SET used=true WHERE hash=$1", digest(cookie.Value)); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	if err = a.issue(w, r, tx, account, sid); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
	}
}
func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("idp_refresh"); err == nil {
		if _, err = a.db.Exec(r.Context(), "UPDATE sessions SET revoked=true WHERE id IN (SELECT session_id FROM refresh_tokens WHERE hash=$1)", digest(cookie.Value)); err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "idp_refresh", Path: "/api/v1/auth", MaxAge: -1, HttpOnly: true, Secure: strings.HasPrefix(a.origin, "https://"), SameSite: http.SameSiteLaxMode})
	w.WriteHeader(204)
}
func (a *app) consume(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	purpose := "activate"
	if strings.HasSuffix(r.URL.Path, "reset") {
		purpose = "reset"
	}
	if strings.HasSuffix(r.URL.Path, "confirm-email") {
		purpose = "confirm-email"
	}
	if a.limited(r, in.Token) {
		fail(w, r, 429, "RATE_LIMITED")
		return
	}
	var hash string
	var err error
	if purpose != "confirm-email" {
		hash, err = domain.HashPassword(in.Password)
		if err != nil {
			fail(w, r, 400, "INVALID_PASSWORD")
			return
		}
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var account, email string
	err = tx.QueryRow(r.Context(), "UPDATE challenges SET used=true WHERE hash=$1 AND purpose=$2 AND NOT used AND expires_at>now() RETURNING account_id::text,target_email", digest(in.Token), purpose).Scan(&account, &email)
	if err != nil {
		fail(w, r, 400, "INVALID_CHALLENGE")
		return
	}
	if purpose == "confirm-email" {
		var old string
		err = tx.QueryRow(r.Context(), "SELECT email FROM accounts WHERE id=$1 FOR UPDATE", account).Scan(&old)
		if err == nil {
			var updated pgconn.CommandTag
			updated, err = tx.Exec(r.Context(), "UPDATE accounts SET email=$2,pending_email=NULL WHERE id=$1 AND pending_email=$2", account, email)
			if err == nil && updated.RowsAffected() == 0 {
				fail(w, r, 400, "INVALID_CHALLENGE")
				return
			}
		}
		if err == nil {
			payload, _ := json.Marshal(map[string]any{"recipient": old, "subject": "IDP Platform — адрес изменён", "body": "Подтверждён новый адрес электронной почты.", "expires_at": time.Now().Add(time.Hour)})
			_, err = tx.Exec(r.Context(), `INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,topic,correlation_id,expires_at) VALUES(gen_random_uuid(),'employee.auth_mail_requested.v1',$1,1,1,now(),$2,'employee.auth-mail',$3,now()+interval '1 hour')`, account, payload, r.Header.Get("X-Request-ID"))
		}
	} else {
		_, err = tx.Exec(r.Context(), "UPDATE accounts SET password_hash=$2,confirmed=true WHERE id=$1", account, hash)
	}
	if err == nil {
		_, err = tx.Exec(r.Context(), "UPDATE sessions SET revoked=true WHERE account_id=$1", account)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		fail(w, r, 409, "CONFLICT")
		return
	}
	w.WriteHeader(204)
}
func (a *app) forgot(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.limited(r, in.Email) {
		fail(w, r, 429, "RATE_LIMITED")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var account, email string
	err = tx.QueryRow(r.Context(), "SELECT id::text,email FROM accounts WHERE email=$1 AND confirmed", strings.ToLower(in.Email)).Scan(&account, &email)
	if err == nil {
		err = a.challenge(r.Context(), tx, account, email, "reset", r.Header.Get("X-Request-ID"))
		if err == nil {
			err = tx.Commit(r.Context())
		}
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	w.WriteHeader(202)
}
func (a *app) password(w http.ResponseWriter, r *http.Request, i identity) {
	var in struct {
		Current  string `json:"current_password"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if a.limited(r, i.AccountID) {
		fail(w, r, 429, "RATE_LIMITED")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var old string
	err = tx.QueryRow(r.Context(), "SELECT password_hash FROM accounts WHERE id=$1 FOR UPDATE", i.AccountID).Scan(&old)
	if err != nil || !domain.VerifyPassword(old, in.Current) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	hash, err := domain.HashPassword(in.Password)
	if err != nil {
		fail(w, r, 400, "INVALID_PASSWORD")
		return
	}
	_, err = tx.Exec(r.Context(), "UPDATE accounts SET password_hash=$2 WHERE id=$1", i.AccountID, hash)
	if err == nil {
		_, err = tx.Exec(r.Context(), "UPDATE sessions SET revoked=true WHERE account_id=$1", i.AccountID)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	w.WriteHeader(204)
}
func (a *app) email(w http.ResponseWriter, r *http.Request, i identity) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Email = strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(in.Email) || in.Email == i.Email {
		fail(w, r, 400, "INVALID_EMAIL")
		return
	}
	if a.limited(r, i.AccountID) {
		fail(w, r, 429, "RATE_LIMITED")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	var hash string
	if err = tx.QueryRow(r.Context(), "SELECT password_hash FROM accounts WHERE id=$1 FOR UPDATE", i.AccountID).Scan(&hash); err != nil || !domain.VerifyPassword(hash, in.Password) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	_, err = tx.Exec(r.Context(), "UPDATE accounts SET pending_email=$2 WHERE id=$1", i.AccountID, in.Email)
	if err == nil {
		err = a.challenge(r.Context(), tx, i.AccountID, in.Email, "confirm-email", r.Header.Get("X-Request-ID"))
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		fail(w, r, 409, "CONFLICT")
		return
	}
	w.WriteHeader(202)
}

type employeeInput struct {
	Name         string   `json:"full_name"`
	Email        string   `json:"email"`
	Department   *string  `json:"department_id"`
	Manager      *string  `json:"manager_id"`
	Position     string   `json:"position"`
	PositionID   *string  `json:"position_id"`
	Profile      *string  `json:"position_profile_id,omitempty"`
	Roles        []string `json:"roles"`
	HRDepartment *string  `json:"hr_department_id"`
	Active       bool     `json:"active"`
	Employed     *bool    `json:"employed,omitempty"`
	Revision     int64    `json:"revision"`
}

func (a *app) save(w http.ResponseWriter, r *http.Request, i identity, update bool) {
	if !has(i, "hr_admin") {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	in := employeeInput{Active: true}
	if !decode(w, r, &in) {
		return
	}
	if !update && in.Employed != nil || len(strings.TrimSpace(in.Name)) == 0 || len(in.Name) > 200 || len(in.Position) > 200 || !validEmail(in.Email) || len(in.Roles) == 0 {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	seen := map[string]bool{}
	for _, role := range in.Roles {
		if seen[role] || role != "employee" && role != "manager" && role != "hr_admin" {
			fail(w, r, 400, "INVALID_ROLE")
			return
		}
		seen[role] = true
	}

	id := r.PathValue("id")
	if update && (!a.allowed(r.Context(), i, id)) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(r.Context())
	i.HRDepartment, err = lockHR(r.Context(), tx, i)
	if err != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	if i.HRDepartment != nil && (in.Department == nil || *in.Department != *i.HRDepartment || seen["hr_admin"] && (in.HRDepartment == nil || *in.HRDepartment != *i.HRDepartment)) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	requestedPosition := in.PositionID
	if requestedPosition != nil && *requestedPosition != "" {
		if !uuidField(*requestedPosition) {
			fail(w, r, 400, "INVALID_POSITION")
			return
		}
		err = tx.QueryRow(r.Context(), "SELECT name FROM positions WHERE id=$1", *requestedPosition).Scan(&in.Position)
		if err != nil {
			fail(w, r, 400, "INVALID_POSITION")
			return
		}
	} else if requestedPosition != nil {
		in.PositionID, in.Position = nil, ""
	}
	var priorPosition *string
	resolvePosition := func(priorLabel string) error {
		if requestedPosition != nil || in.Position == "" {
			return nil
		}
		if priorPosition != nil && in.Position == priorLabel {
			in.PositionID = priorPosition
			return nil
		}
		var err error
		in.PositionID, err = ensurePosition(r.Context(), tx, in.Position, nil)
		return err
	}
	var account string
	var wasActive bool
	setProfile := in.Profile != nil
	if setProfile && *in.Profile != "" && !uuidField(*in.Profile) {
		fail(w, r, 400, "INVALID_POSITION_PROFILE")
		return
	}
	if in.Profile != nil && *in.Profile == "" {
		in.Profile = nil
	}
	checkProfile := func() bool {
		if in.Profile == nil {
			return true
		}
		found, err := a.profileExists(r.Context(), *in.Profile)
		if err != nil {
			fail(w, r, 503, "UNAVAILABLE")
		} else if !found {
			fail(w, r, 400, "INVALID_POSITION_PROFILE")
		}
		return err == nil && found
	}
	if update {
		var inScope bool
		var priorProfile *string
		var priorLabel string
		if err = tx.QueryRow(r.Context(), "SELECT ($2::uuid IS NULL OR department_id=$2), position_profile_id::text, position_id::text, position, (active AND hris_employed) FROM employees WHERE id=$1 FOR UPDATE", id, i.HRDepartment).Scan(&inScope, &priorProfile, &priorPosition, &priorLabel, &wasActive); err != nil || !inScope {
			fail(w, r, 403, "FORBIDDEN")
			return
		}
		if err = resolvePosition(priorLabel); err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
		if a.hris != nil && a.hris.client != nil {
			var linked bool
			var before personnel
			err = tx.QueryRow(r.Context(), `SELECT full_name,department_id::text,manager_id::text,position,hris_employed,
    EXISTS(SELECT 1 FROM external_employee_mappings WHERE source=$2 AND employee_id=e.id)
    FROM employees e WHERE id=$1`, id, a.hris.source).Scan(&before.Name, &before.Department, &before.Manager, &before.Position, &before.Employed, &linked)
			if err != nil {
				fail(w, r, 503, "UNAVAILABLE")
				return
			}
			if linked {
				policy, err := owners(r.Context(), tx, a.hris.source)
				if err != nil {
					fail(w, r, 503, "UNAVAILABLE")
					return
				}
				if policy["name"] && in.Name != before.Name || policy["position"] && (!reflect.DeepEqual(in.PositionID, priorPosition) || in.Position != before.Position || setProfile && !reflect.DeepEqual(in.Profile, priorProfile)) ||
					policy["employment"] && in.Employed != nil && *in.Employed != before.Employed ||
					policy["organization"] && (!reflect.DeepEqual(in.Manager, before.Manager) || !reflect.DeepEqual(in.Department, before.Department)) {
					fail(w, r, 409, "HRIS_FIELD_OWNED")
					return
				}
			}
		}
		if in.Manager != nil {
			var cycle bool
			if err = tx.QueryRow(r.Context(), `WITH RECURSIVE ancestors AS (SELECT id,manager_id FROM employees WHERE id=$1 UNION SELECT e.id,e.manager_id FROM employees e JOIN ancestors a ON e.id=a.manager_id) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=$2)`, *in.Manager, id).Scan(&cycle); err != nil || cycle {
				fail(w, r, 400, "MANAGER_CYCLE")
				return
			}
		}
		if setProfile && !reflect.DeepEqual(in.Profile, priorProfile) && !checkProfile() {
			return
		}
		tag, e := tx.Exec(r.Context(), "UPDATE employees SET full_name=$2,department_id=$3,manager_id=$4,position=$5,position_profile_id=CASE WHEN $9 THEN $10::uuid WHEN position_id IS NOT DISTINCT FROM $11::uuid THEN position_profile_id ELSE NULL END,position_id=$11,active=$6,revision=revision+1,hris_employed=COALESCE($8,hris_employed) WHERE id=$1 AND revision=$7", id, in.Name, in.Department, in.Manager, in.Position, in.Active, in.Revision, in.Employed, setProfile, in.Profile, in.PositionID)
		err = e
		if err == nil && tag.RowsAffected() != 1 {
			fail(w, r, 409, "VERSION_CONFLICT")
			return
		}
		if err == nil {
			err = tx.QueryRow(r.Context(), "SELECT id::text FROM accounts WHERE employee_id=$1 AND email=$2", id, strings.ToLower(in.Email)).Scan(&account)
		}
		if err == nil {
			_, err = tx.Exec(r.Context(), "DELETE FROM role_assignments WHERE account_id=$1", account)
		}
		if err == nil {
			_, err = tx.Exec(r.Context(), "UPDATE sessions SET revoked=true WHERE account_id=$1", account)
		}
	} else {
		if err = resolvePosition(""); err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
		if !checkProfile() {
			return
		}
		err = tx.QueryRow(r.Context(), "INSERT INTO employees(full_name,department_id,manager_id,position,active,position_profile_id,position_id) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING id::text", in.Name, in.Department, in.Manager, in.Position, in.Active, in.Profile, in.PositionID).Scan(&id)
		if err == nil {
			err = tx.QueryRow(r.Context(), "INSERT INTO accounts(employee_id,email) VALUES($1,$2) RETURNING id::text", id, strings.ToLower(in.Email)).Scan(&account)
		}
		if err == nil && !a.oidc() {
			err = a.challenge(r.Context(), tx, account, strings.ToLower(in.Email), "activate", r.Header.Get("X-Request-ID"))
		}
	}
	if err == nil {
		var revision int64
		var hire string
		var active, employed bool
		var profile *string
		err = tx.QueryRow(r.Context(), "SELECT revision,hire_id::text,(active AND hris_employed),hris_employed,position_profile_id::text FROM employees WHERE id=$1", id).Scan(&revision, &hire, &active, &employed, &profile)
		if err == nil {
			change, marshalErr := json.Marshal(in)
			err = marshalErr
			if err == nil {
				_, err = tx.Exec(r.Context(), "INSERT INTO employee_history(employee_id,actor_id,revision,change) VALUES($1,$2,$3,$4)", id, i.AccountID, revision, change)
			}
			eventType := "employee.updated.v1"
			if !update {
				eventType = "employee.hired.v1"
			} else if wasActive && !active {
				eventType = "employee.deactivated.v1"
			}
			if err == nil {
				payload := map[string]any{"employee_id": id, "hire_id": hire, "department_id": in.Department, "manager_id": in.Manager,
					"position": in.Position, "position_id": in.PositionID, "position_profile_id": profile, "active": active, "employed": employed, "auth_revision": revision}
				err = personnelEvent(r.Context(), tx, eventType, id, revision, payload, r.Header.Get("X-Request-ID"))
			}
		}
	}
	for _, role := range in.Roles {
		if err != nil {
			break
		}
		var dep *string
		if role == "hr_admin" {
			dep = in.HRDepartment
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO role_assignments(account_id,role,department_id) VALUES($1,$2,$3)", account, role, dep)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		fail(w, r, 409, "CONFLICT")
		return
	}
	writeJSON(w, 200, map[string]string{"id": id})
}
func (a *app) create(w http.ResponseWriter, r *http.Request, i identity) { a.save(w, r, i, false) }
func (a *app) update(w http.ResponseWriter, r *http.Request, i identity) { a.save(w, r, i, true) }
func (a *app) get(w http.ResponseWriter, r *http.Request, i identity) {
	id := r.PathValue("id")
	if !a.allowed(r.Context(), i, id) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var in employeeInput
	var employee string
	err := a.db.QueryRow(r.Context(), "SELECT e.id::text,e.full_name,a.email,e.department_id::text,e.manager_id::text,e.position,e.active,e.revision,e.hris_employed,e.position_profile_id::text,e.position_id::text FROM employees e JOIN accounts a ON a.employee_id=e.id WHERE e.id=$1", id).Scan(&employee, &in.Name, &in.Email, &in.Department, &in.Manager, &in.Position, &in.Active, &in.Revision, &in.Employed, &in.Profile, &in.PositionID)
	if err != nil {
		fail(w, r, 404, "NOT_FOUND")
		return
	}
	rows, err := a.db.Query(r.Context(), "SELECT role,department_id::text FROM role_assignments WHERE account_id=(SELECT id FROM accounts WHERE employee_id=$1)", id)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer rows.Close()
	in.Roles = []string{}
	for rows.Next() {
		var role string
		var dep *string
		if err = rows.Scan(&role, &dep); err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
		in.Roles = append(in.Roles, role)
		if role == "hr_admin" {
			in.HRDepartment = dep
		}
	}
	if rows.Err() != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]any{"id": employee, "profile": in})
}
func (a *app) list(w http.ResponseWriter, r *http.Request, i identity) {
	query := r.URL.Query()
	page, limit := 1, 20
	var err error
	if value := query.Get("page_size"); value != "" {
		limit, err = strconv.Atoi(value)
	} else if value := query.Get("limit"); value != "" {
		limit, err = strconv.Atoi(value)
	}
	if err != nil || limit != 20 && limit != 50 && limit != 100 {
		fail(w, r, 400, "INVALID_PAGINATION")
		return
	}
	if value := query.Get("page"); value != "" {
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 || page > 1+(int(^uint(0)>>1)/limit) {
			fail(w, r, 400, "INVALID_PAGINATION")
			return
		}
	}
	offset := (page - 1) * limit
	if value := query.Get("offset"); value != "" {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 || query.Has("page") || query.Has("page_size") {
			fail(w, r, 400, "INVALID_PAGINATION")
			return
		}
		page = offset/limit + 1
	}
	search := r.URL.Query().Get("q")
	if len(search) > 200 {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope != "" && scope != "team" {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	manager := has(i, "manager")
	if scope == "team" && !manager {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	activeOnly := query.Get("active_only")
	if activeOnly != "" && activeOnly != "true" && activeOnly != "false" {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	const selection = ` FROM employees e JOIN accounts a ON a.employee_id=e.id
 WHERE ((NOT $6 AND e.id=$1) OR ($2 AND e.manager_id=$1) OR ($3 AND ($4::uuid IS NULL OR e.department_id=$4)))
 AND (e.full_name ILIKE '%'||$5||'%' OR a.email ILIKE '%'||$5||'%') AND (NOT $7 OR (e.active AND e.hris_employed))`
	args := []any{i.EmployeeID, manager, scope != "team" && has(i, "hr_admin"), i.HRDepartment, search, scope == "team", activeOnly == "true"}
	var total int
	if err := a.db.QueryRow(r.Context(), "SELECT count(*)"+selection, args...).Scan(&total); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT e.id::text,e.full_name,a.email,e.position,(e.active AND e.hris_employed),e.revision`+
		selection+" ORDER BY e.full_name,e.id LIMIT $8 OFFSET $9", append(args, limit, offset)...)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer rows.Close()
	result := []any{}
	for rows.Next() {
		var id, name, email, position string
		var active bool
		var revision int64
		if err = rows.Scan(&id, &name, &email, &position, &active, &revision); err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
		result = append(result, map[string]any{"id": id, "full_name": name, "email": email, "position": position, "active": active, "revision": revision})
	}
	if rows.Err() != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]any{"items": result, "page": page, "page_size": limit, "total": total})
}
func (a *app) departments(w http.ResponseWriter, r *http.Request, i identity) {
	var result json.RawMessage
	// A scoped HR grant covers the named department only, regardless of its parent or children.
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(jsonb_build_object(
 'id',id,'name',name,'parent_id',CASE WHEN $1::uuid IS NULL THEN parent_id END,'revision',revision)
 ORDER BY name,id),'[]') FROM departments WHERE $1::uuid IS NULL OR id=$1`, i.HRDepartment).Scan(&result)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, result)
}

func (a *app) department(w http.ResponseWriter, r *http.Request, i identity) {
	if !has(i, "hr_admin") || i.HRDepartment != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var in struct {
		Name     string  `json:"name"`
		Parent   *string `json:"parent_id"`
		Revision int64   `json:"revision"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 200 || strings.ContainsRune(in.Name, 0) ||
		in.Parent != nil && !uuidField(*in.Parent) || id != "" && (!uuidField(id) || in.Revision < 1) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(ctx)
	scope, err := lockHR(ctx, tx, i)
	if err != nil || scope != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	status := 200
	if id == "" {
		status = 201
	}
	if id != "" && a.hris != nil && a.hris.client != nil {
		var owned bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM departments d JOIN external_department_mappings m
 ON m.department_id=d.id JOIN field_source_policies p ON p.source=m.source
 WHERE d.id=$1 AND m.source=$2 AND p.field_group='organization' AND p.owner='HRIS'
 AND (d.name<>$3 OR (d.parent_id IS DISTINCT FROM $4::uuid AND (
 SELECT payload ? 'parent_department_id' FROM hris_records
 WHERE source=m.source AND external_id=m.external_id AND target='ORGANIZATION'
 ORDER BY version DESC,received_at DESC,record_id LIMIT 1))))`,
			id, a.hris.source, in.Name, in.Parent).Scan(&owned)
		if err != nil {
			fail(w, r, 503, "UNAVAILABLE")
			return
		}
		if owned {
			fail(w, r, 409, "HRIS_FIELD_OWNED")
			return
		}
	}
	id, revision, err := changeDepartment(ctx, tx, id, in.Name, in.Parent, in.Revision)
	if errors.Is(err, errDepartmentCycle) {
		fail(w, r, 409, "DEPARTMENT_CYCLE")
		return
	}
	if err == nil {
		err = personnelEvent(ctx, tx, "employee.organization_changed.v1", id, revision,
			map[string]any{"department_id": id, "name": in.Name, "revision": revision, "parent_id": in.Parent}, r.Header.Get("X-Request-ID"))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		fail(w, r, 409, "CONFLICT")
		return
	}
	writeJSON(w, status, map[string]any{"id": id, "revision": revision})
}
func (a *app) bootstrap(ctx context.Context, email, name string) error {
	if !validEmail(email) || name == "" {
		return fmt.Errorf("valid bootstrap email and name required")
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(820114)"); err != nil {
		return err
	}
	var exists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM accounts)").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errors.New("installation already initialized")
	}
	var employee, account, hire, position string
	var revision int64
	var active bool
	if err = tx.QueryRow(ctx, `INSERT INTO employees(full_name) VALUES($1)
 RETURNING id::text,hire_id::text,position,revision,(active AND hris_employed)`, name).Scan(&employee, &hire, &position, &revision, &active); err != nil {
		return err
	}
	if err = tx.QueryRow(ctx, "INSERT INTO accounts(employee_id,email) VALUES($1,$2) RETURNING id::text", employee, strings.ToLower(email)).Scan(&account); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "INSERT INTO role_assignments(account_id,role) VALUES($1,'employee'),($1,'hr_admin')", account); err != nil {
		return err
	}
	var cid string
	if err = tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&cid); err != nil {
		return err
	}
	if err = a.challenge(ctx, tx, account, email, "activate", cid); err != nil {
		return err
	}
	if err = personnelEvent(ctx, tx, "employee.hired.v1", employee, revision, map[string]any{
		"employee_id": employee, "hire_id": hire, "department_id": nil, "manager_id": nil,
		"position": position, "position_profile_id": nil, "active": active, "auth_revision": revision,
	}, cid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
