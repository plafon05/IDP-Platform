package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
)

type hrisRecord struct {
	RecordID         string          `json:"record_id"`
	Target           string          `json:"target"`
	ExternalID       string          `json:"external_id"`
	Version          int64           `json:"version"`
	Name             string          `json:"name"`
	Email            string          `json:"email,omitempty"`
	Department       string          `json:"department_id,omitempty"`
	ParentDepartment json.RawMessage `json:"parent_department_id,omitempty"`
	Manager          string          `json:"manager_id,omitempty"`
	Position         string          `json:"position_code,omitempty"`
	Qualification    string          `json:"qualification_code,omitempty"`
	HireKey          string          `json:"hire_key,omitempty"`
	Employed         *bool           `json:"employed,omitempty"`
}

type hrisPage struct {
	Records []hrisRecord `json:"records"`
	Next    string       `json:"next_cursor"`
	More    *bool        `json:"has_more"`
}

func externalKey(s string) bool {
	return len(s) > 0 && len(s) <= 255 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (r hrisRecord) valid() bool {
	if !externalKey(r.RecordID) || !externalKey(r.ExternalID) || r.Version < 1 ||
		strings.TrimSpace(r.Name) == "" || len(r.Name) > 200 || strings.IndexFunc(r.Name, unicode.IsControl) >= 0 {
		return false
	}
	switch r.Target {
	case "EMPLOYEE":
		return len(r.ParentDepartment) == 0 && r.Employed != nil && externalKey(r.HireKey) && externalKey(r.Department) && externalKey(r.Position) && len(r.Position) <= 200 &&
			(r.Qualification == "" || externalKey(r.Qualification)) && (r.Manager == "" || externalKey(r.Manager)) &&
			(r.Email == "" || len(r.Email) <= 254 && validEmail(r.Email))
	case "ORGANIZATION":
		_, validParent := r.parentDepartment()
		return validParent && r.Employed == nil && r.HireKey == "" && r.Department == "" && r.Position == "" && r.Qualification == "" && r.Manager == "" && r.Email == ""
	}
	return false
}

// Omission leaves the local relationship unchanged. Explicit null identifies a root.
func (r hrisRecord) parentDepartment() (*string, bool) {
	if len(r.ParentDepartment) == 0 {
		return nil, true
	}
	var parent *string
	err := json.Unmarshal(r.ParentDepartment, &parent)
	return parent, err == nil && (parent == nil || externalKey(*parent))
}

type hrisError string

func (e hrisError) Error() string { return string(e) }

type HRISClientPort interface {
	FetchChanges(context.Context, string) (hrisPage, error)
}
type restHRIS struct {
	endpoint url.URL
	token    string
	client   *http.Client
}

func (c restHRIS) FetchChanges(ctx context.Context, cursor string) (hrisPage, error) {
	endpoint := c.endpoint
	query := endpoint.Query()
	query.Set("cursor", cursor)
	endpoint.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return hrisPage{}, hrisError("HRIS_REQUEST")
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return hrisPage{}, hrisError("HRIS_TIMEOUT")
		}
		return hrisPage{}, hrisError("HRIS_UNAVAILABLE")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return hrisPage{}, hrisError(fmt.Sprintf("HRIS_HTTP_%d", res.StatusCode))
	}
	const maxBody = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if errors.Is(err, context.DeadlineExceeded) {
		return hrisPage{}, hrisError("HRIS_TIMEOUT")
	}
	var page hrisPage
	if err != nil || len(data) > maxBody || json.Unmarshal(data, &page) != nil ||
		page.Records == nil || page.More == nil || len(page.Records) > 100 || len(page.Next) > 2048 ||
		(*page.More || len(page.Records) > 0) && (page.Next == "" || page.Next == cursor) {
		return hrisPage{}, hrisError("HRIS_INVALID_PAGE")
	}
	for _, record := range page.Records {
		if !record.valid() {
			return hrisPage{}, hrisError("HRIS_INVALID_RECORD")
		}
	}
	return page, nil
}

type HRISImportService struct {
	app      *app
	source   string
	client   HRISClientPort
	interval time.Duration
	retry    chan string
}

func configureHRIS(a *app) (*HRISImportService, error) {
	source := os.Getenv("HRIS_SOURCE")
	if source == "" {
		source = "hris"
	}
	if !externalKey(source) {
		return nil, errors.New("invalid HRIS source")
	}
	h := &HRISImportService{app: a, source: source, retry: make(chan string, 1), interval: 5 * time.Minute}
	endpoint := os.Getenv("HRIS_URL")
	if endpoint == "" {
		return h, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid HRIS URL")
	}
	if value := os.Getenv("HRIS_INTERVAL"); value != "" {
		h.interval, err = time.ParseDuration(value)
		if err != nil || h.interval < time.Second {
			return nil, errors.New("invalid HRIS interval")
		}
	}
	h.client = restHRIS{endpoint: *u, token: os.Getenv("HRIS_TOKEN"), client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	return h, nil
}

func (h *HRISImportService) poll(ctx context.Context) {
	if h.client == nil {
		return
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		var operation string
		select {
		case <-ctx.Done():
			return
		case operation = <-h.retry:
		case <-timer.C:
		}
		if err := h.RunImportCycle(ctx, operation); err != nil && ctx.Err() == nil {
			var code hrisError
			if !errors.As(err, &code) {
				code = "HRIS_STORAGE"
			}
			slog.Warn("HRIS import failed", "source", h.source, "code", code)
		}
		timer.Reset(h.interval)
	}
}

type checkpointPort interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (h *HRISImportService) FetchDataUseCase(ctx context.Context, storage checkpointPort) (string, hrisPage, error) {
	var cursor string
	if err := storage.QueryRow(ctx, "SELECT checkpoint FROM sync_state WHERE source=$1", h.source).Scan(&cursor); err != nil {
		return "", hrisPage{}, err
	}
	page, err := h.client.FetchChanges(ctx, cursor)
	return cursor, page, err
}

func (h *HRISImportService) RunImportCycle(parent context.Context, operation string) (result error) {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	conn, err := h.app.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	var locked bool
	if err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock(hashtextextended('hris:' || $1,0))", h.source).Scan(&locked); err != nil {
		// A canceled lock query may have succeeded on the server.
		raw := conn.Hijack()
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		return errors.Join(err, raw.Close(cleanup))
	}
	if !locked {
		return nil
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		if _, err := conn.Exec(cleanup, "SELECT pg_advisory_unlock(hashtextextended('hris:' || $1,0))", h.source); err != nil {
			raw := conn.Hijack()
			result = errors.Join(result, err, raw.Close(cleanup))
		}
	}()
	if err = conn.QueryRow(ctx, `INSERT INTO sync_state(source,attempted_at,operation_id,running)
 VALUES($1,now(),COALESCE(NULLIF($2,''),gen_random_uuid()::text),true)
 ON CONFLICT(source) DO UPDATE SET attempted_at=excluded.attempted_at,operation_id=excluded.operation_id,running=true
 RETURNING operation_id`, h.source, operation).Scan(&operation); err != nil {
		return err
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		var code *string
		if result != nil {
			text := "HRIS_STORAGE"
			var external hrisError
			if errors.As(result, &external) {
				text = string(external)
			}
			if ctx.Err() != nil {
				text = "HRIS_CYCLE_INTERRUPTED"
			}
			code = &text
		}
		_, err := conn.Exec(cleanup, `UPDATE sync_state SET running=false,error_code=$2,
  successful_at=CASE WHEN $2::text IS NULL THEN now() ELSE successful_at END WHERE source=$1`, h.source, code)
		result = errors.Join(result, err)
	}()
	for pages := 0; pages < 100; pages++ {
		cursor, page, err := h.FetchDataUseCase(ctx, conn)
		if err != nil {
			return err
		}
		if err = h.ApplyDataUseCase(ctx, conn, page, cursor, operation); err != nil {
			return err
		}
		if !*page.More {
			return nil
		}
	}
	return hrisError("HRIS_PAGE_LIMIT")
}
