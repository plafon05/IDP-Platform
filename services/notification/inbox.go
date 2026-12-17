package main

import (
	"context"
	"crypto/rsa"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type inbox struct {
	db      *pgxpool.Pool
	key     *rsa.PublicKey
	mu      sync.Mutex
	signals map[string]*inboxSignal
	slots   chan struct{}
}

type inboxSignal struct {
	wake    chan struct{}
	readers int
}

type inboxActor struct {
	Employee string `json:"employee_id"`
	Admin    bool   `json:"catalog_admin"`
}

var errIdentity = errors.New("notification session unavailable")
var categories = []string{"plans", "plan_status", "deadlines", "review", "checkpoints", "assessments"}

func (i *inbox) register(mux *http.ServeMux) {
	const path = "/api/v1/notifications"
	mux.HandleFunc("GET "+path, i.protect(i.list))
	mux.HandleFunc("GET "+path+"/stream", i.protect(i.stream))
	mux.HandleFunc("GET "+path+"/settings", i.protect(i.settings))
	mux.HandleFunc("PUT "+path+"/settings", i.protect(i.saveSettings))
	mux.HandleFunc("POST "+path+"/{id}/read", i.protect(i.read))
	mux.HandleFunc("POST "+path+"/{id}/retry-email", i.protect(i.retryEmail))
}

func (i *inbox) actor(r *http.Request) (inboxActor, error) {
	var result inboxActor
	secret := os.Getenv("INTERNAL_SERVICE_TOKEN")
	if secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) != 1 {
		return result, errIdentity
	}
	assertion := r.Header.Get("X-Actor-Assertion")
	token, err := jwt.Parse(assertion, func(*jwt.Token) (any, error) { return i.key, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience("notification"), jwt.WithExpirationRequired())
	if err != nil {
		return result, errIdentity
	}
	claims := token.Claims.(jwt.MapClaims)
	employee, _ := claims["employee_id"].(string)
	requestID := r.Header.Get("X-Request-ID")
	if !checkpointID(employee) || claims["request_id"] != requestID {
		return result, errIdentity
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://employee:8080/internal/v1/notification/scope", nil)
	if err != nil {
		return result, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("NOTIFICATION_EMPLOYEE_TOKEN"))
	req.Header.Set("X-Actor-Assertion", assertion)
	req.Header.Set("X-Request-ID", requestID)
	response, err := internalClient.Do(req)
	if err != nil {
		return result, err
	}
	defer response.Body.Close()
	if response.StatusCode == 401 || response.StatusCode == 403 {
		return result, errIdentity
	}
	if response.StatusCode != 200 {
		return result, errors.New("Employee session check unavailable")
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result); err != nil {
		return result, err
	}
	if result.Employee != employee {
		return result, errIdentity
	}
	return result, nil
}
func (i *inbox) protect(sub func(http.ResponseWriter, *http.Request, inboxActor)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, err := i.actor(r)
		if errors.Is(err, errIdentity) {
			inboxError(w, r, 401, "UNAUTHORIZED")
			return
		}
		if err != nil {
			inboxError(w, r, 503, "UNAVAILABLE")
			return
		}
		sub(w, r, actor)
	}
}

func inboxJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if data != nil {
		_ = json.NewEncoder(w).Encode(data)
	}
}
func inboxError(w http.ResponseWriter, r *http.Request, status int, code string) {
	inboxJSON(w, status, map[string]string{"code": code, "message": http.StatusText(status), "correlation_id": r.Header.Get("X-Request-ID")})
}

func cursor(value string) (int64, error) {
	if value == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("invalid cursor")
	}
	return n, nil
}

type notificationRecord struct {
	ID         int64      `json:"id"`
	Category   string     `json:"category"`
	Kind       string     `json:"kind"`
	Title      string     `json:"title"`
	Plan       *string    `json:"plan_id"`
	Created    time.Time  `json:"created_at"`
	Read       *time.Time `json:"read_at"`
	MailStatus *string    `json:"mail_status"`
}

func (i *inbox) records(ctx context.Context, employee string, after *int64) ([]notificationRecord, error) {
	query := `SELECT n.id,n.category,n.kind,n.title,n.plan_id::text,n.created_at,n.read_at,j.status
 FROM notifications n LEFT JOIN delivery_jobs j ON j.notification_id=n.id
 WHERE n.recipient_id=$1 AND n.visible`
	var args []any
	args = append(args, employee)
	if after == nil {
		query += " ORDER BY n.id DESC LIMIT 50"
	} else {
		query += " AND n.id>$2 ORDER BY n.id LIMIT 50"
		args = append(args, *after)
	}
	rows, err := i.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := []notificationRecord{}
	for rows.Next() {
		var n notificationRecord
		if err = rows.Scan(&n.ID, &n.Category, &n.Kind, &n.Title, &n.Plan, &n.Created, &n.Read, &n.MailStatus); err != nil {
			return nil, err
		}
		records = append(records, n)
	}
	return records, rows.Err()
}

func (i *inbox) list(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var after *int64
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := cursor(raw)
		if err != nil {
			inboxError(w, r, 400, "INVALID_CURSOR")
			return
		}
		after = &n
	}
	// Read the cursor before the list. Writes between the two reads may be
	// returned twice during stream startup, and are coalesced by notification ID.
	var count, latest int64
	err := i.db.QueryRow(ctx, `SELECT count(*) FILTER(WHERE read_at IS NULL),coalesce(max(id),0)
 FROM notifications WHERE recipient_id=$1 AND visible`, actor.Employee).Scan(&count, &latest)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	items, err := i.records(ctx, actor.Employee, after)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	inboxJSON(w, 200, map[string]any{"items": items, "unread": count, "cursor": latest})
}

func (i *inbox) read(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	id, err := cursor(r.PathValue("id"))
	if err != nil || id < 1 {
		inboxError(w, r, 400, "INVALID_INPUT")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	tx, err := i.db.Begin(ctx)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, "UPDATE notifications SET read_at=coalesce(read_at,clock_timestamp()) WHERE id=$1 AND recipient_id=$2 AND visible", id, actor.Employee)
	if err == nil && tag.RowsAffected() == 0 {
		inboxError(w, r, 404, "NOT_FOUND")
		return
	}
	if err == nil {
		_, err = tx.Exec(ctx, "SELECT pg_notify('user_notifications',$1)", actor.Employee)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type preference struct {
	Category  string `json:"category"`
	InApp     bool   `json:"in_app"`
	Email     bool   `json:"email"`
	Mandatory bool   `json:"mandatory_in_app"`
}

func (i *inbox) settings(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	var items json.RawMessage
	err := i.db.QueryRow(ctx, `SELECT jsonb_agg(jsonb_build_object('category',c,'in_app',c NOT IN ('assessments','plan_status') OR coalesce(s.in_app,true),
 'email',coalesce(s.email,false),'mandatory_in_app',c NOT IN ('assessments','plan_status')) ORDER BY c)
 FROM unnest($2::text[]) c LEFT JOIN notification_settings s ON s.category=c AND s.recipient_id=$1`, actor.Employee, categories).Scan(&items)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	inboxJSON(w, 200, items)
}
func (i *inbox) saveSettings(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	var input preference
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		inboxError(w, r, 400, "INVALID_INPUT")
		return
	}
	known := false
	for _, category := range categories {
		known = known || input.Category == category
	}
	if !known || mandatoryInApp(input.Category) && !input.InApp {
		inboxError(w, r, 400, "INVALID_INPUT")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	_, err := i.db.Exec(ctx, `INSERT INTO notification_settings(recipient_id,category,in_app,email) VALUES($1,$2,$3,$4)
 ON CONFLICT(recipient_id,category) DO UPDATE SET in_app=excluded.in_app,email=excluded.email`, actor.Employee, input.Category, input.InApp, input.Email)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (i *inbox) retryEmail(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	if !actor.Admin {
		inboxError(w, r, 403, "FORBIDDEN")
		return
	}
	id, err := cursor(r.PathValue("id"))
	if err != nil || id < 1 {
		inboxError(w, r, 400, "INVALID_INPUT")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	tag, err := i.db.Exec(ctx, `UPDATE delivery_jobs SET status='pending',attempts=0,next_attempt_at=clock_timestamp(),error_code=NULL
 WHERE notification_id=$1 AND status='failed' AND error_code='SMTP_FAILURE' AND expires_at>clock_timestamp() AND body IS NOT NULL`, id)
	if err != nil {
		inboxError(w, r, 503, "UNAVAILABLE")
		return
	}
	if tag.RowsAffected() == 0 {
		inboxError(w, r, 409, "CONFLICT")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (i *inbox) subscribe(employee string) func() {
	i.mu.Lock()
	entry := i.signals[employee]
	if entry == nil {
		entry = &inboxSignal{wake: make(chan struct{})}
		i.signals[employee] = entry
	}
	entry.readers++
	i.mu.Unlock()
	return func() {
		i.mu.Lock()
		defer i.mu.Unlock()
		entry.readers--
		if entry.readers == 0 {
			delete(i.signals, employee)
		}
	}
}
func (i *inbox) watch(employee string) <-chan struct{} {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.signals[employee].wake
}
func (i *inbox) wake(employee string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if entry := i.signals[employee]; entry != nil {
		close(entry.wake)
		entry.wake = make(chan struct{})
	}
}
func (i *inbox) listen(ctx context.Context) {
	for ctx.Err() == nil {
		err := i.listenOnce(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("Notification live signal unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
func (i *inbox) listenOnce(ctx context.Context) error {
	conn, err := i.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err = conn.Exec(ctx, "LISTEN user_notifications"); err != nil {
		return err
	}
	for ctx.Err() == nil {
		notice, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		i.wake(notice.Payload)
	}
	return ctx.Err()
}

func (i *inbox) stream(w http.ResponseWriter, r *http.Request, actor inboxActor) {
	raw := r.Header.Get("Last-Event-ID")
	if raw == "" {
		raw = r.URL.Query().Get("after")
	}
	last, err := cursor(raw)
	if err != nil {
		inboxError(w, r, 400, "INVALID_CURSOR")
		return
	}
	select {
	case i.slots <- struct{}{}:
		defer func() { <-i.slots }()
	default:
		inboxError(w, r, 429, "RATE_LIMITED")
		return
	}
	release := i.subscribe(actor.Employee)
	defer release()
	control := http.NewResponseController(w)
	ctx, cancel := context.WithTimeout(r.Context(), 24*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	write := func(text string) bool {
		if err := control.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		_, err := io.WriteString(w, text)
		return err == nil && control.Flush() == nil
	}
	if !write("retry: 1500\n\n") {
		return
	}
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()
	for ctx.Err() == nil {
		wake := i.watch(actor.Employee)
		if _, err = i.actor(r); err != nil {
			return
		}
		items, err := i.records(ctx, actor.Employee, &last)
		if err != nil {
			return
		}
		for _, item := range items {
			data, err := json.Marshal(item)
			if err != nil || !write(fmt.Sprintf("id: %d\nevent: notification\ndata: %s\n\n", item.ID, data)) {
				return
			}
			last = item.ID
		}
		if len(items) == 50 {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
			if !write("event: refresh\ndata: {}\n\n") {
				return
			}
		case <-heartbeat.C:
			if !write(": heartbeat\n\n") {
				return
			}
		}
	}
}
