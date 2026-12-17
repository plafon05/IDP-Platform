package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const reportBucket = "reports"
const leaseDuration = 120 * time.Second

type reportStore struct {
	client    *minio.Client
	font      []byte
	retention time.Duration
	workers   int
}

type reportRequest struct {
	ID      string  `json:"command_id"`
	Format  string  `json:"format"`
	Filters filters `json:"filters"`
}
type reportJob struct {
	ID       string     `json:"job_id"`
	Format   string     `json:"format"`
	State    string     `json:"state"`
	Filters  filters    `json:"filters"`
	Created  time.Time  `json:"created_at"`
	Finished *time.Time `json:"finished_at"`
	Expires  *time.Time `json:"expires_at"`
	Updated  *time.Time `json:"updated_at"`
	Error    *string    `json:"error_code"`
}

func configuredReports() (*reportStore, error) {
	endpoint := os.Getenv("REPORT_MINIO_ENDPOINT")
	if endpoint == "" {
		endpoint = "minio:9000"
	}
	user, password := os.Getenv("REPORT_MINIO_USER"), os.Getenv("REPORT_MINIO_PASSWORD")
	if user == "" || password == "" {
		return nil, errors.New("report storage credentials required")
	}
	client, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(user, password, ""), Secure: os.Getenv("REPORT_MINIO_TLS") == "true", Region: "us-east-1"})
	if err != nil {
		return nil, err
	}
	s := &reportStore{client: client, retention: 7 * 24 * time.Hour, workers: 2}
	font := os.Getenv("REPORT_FONT")
	if font == "" {
		font = "/fonts/DejaVuSans.ttf"
	}
	if s.font, err = os.ReadFile(font); err != nil {
		return nil, errors.New("report font unavailable")
	}
	if value := os.Getenv("REPORT_RETENTION"); value != "" {
		s.retention, err = time.ParseDuration(value)
		if err != nil || s.retention < time.Minute || s.retention > 30*24*time.Hour {
			return nil, errors.New("invalid report retention")
		}
	}
	if value := os.Getenv("REPORT_WORKERS"); value != "" {
		s.workers, err = strconv.Atoi(value)
		if err != nil || s.workers < 1 || s.workers > 4 {
			return nil, errors.New("invalid report worker count")
		}
	}
	return s, nil
}

func (a *app) registerReports(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/analytics/reports", a.createReport)
	mux.HandleFunc("GET /api/v1/analytics/reports", a.listReports)
	mux.HandleFunc("GET /api/v1/analytics/reports/{id}", a.readReport)
	mux.HandleFunc("GET /api/v1/analytics/reports/{id}/file", a.downloadReport)
}

func (a *app) createReport(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	scope, err := a.scope(ctx, r, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	now := time.Now()
	var request reportRequest
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&request) != nil || d.Decode(new(any)) != io.EOF || !uuid(request.ID) || request.Format != "xlsx" && request.Format != "pdf" {
		problem(w, r, errInput)
		return
	}
	if _, _, err = request.Filters.bounds(now); err != nil {
		problem(w, r, err)
		return
	}
	if request.Filters.Employee != "" && !canSee(scope, []string{request.Filters.Employee}) {
		problem(w, r, errForbidden)
		return
	}
	var status string
	err = a.db.QueryRow(ctx, `INSERT INTO report_jobs(id,owner_id,format,filters) VALUES($1,$2,$3,$4)
 ON CONFLICT(id) DO UPDATE SET id=excluded.id
 WHERE report_jobs.owner_id=excluded.owner_id AND report_jobs.format=excluded.format AND report_jobs.filters=excluded.filters
 RETURNING state`, request.ID, scope.Account, request.Format, request.Filters).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 409, map[string]string{"code": "COMMAND_CONFLICT", "message": "Report command conflicts with an existing job"})
		return
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/analytics/reports/"+request.ID)
	writeJSON(w, 202, map[string]string{"job_id": request.ID, "state": status})
}

const reportFields = "id::text,format,state,filters,created_at,finished_at,expires_at,updated_at,error_code"

type scanner interface{ Scan(...any) error }

func parseReport(r scanner) (reportJob, error) {
	var job reportJob
	err := r.Scan(&job.ID, &job.Format, &job.State, &job.Filters, &job.Created, &job.Finished, &job.Expires, &job.Updated, &job.Error)
	return job, err
}

func (a *app) listReports(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	scope, err := a.scope(ctx, r, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, err := a.db.Query(ctx, "SELECT "+reportFields+" FROM report_jobs WHERE owner_id=$1 ORDER BY created_at DESC,id LIMIT 50", scope.Account)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	jobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (reportJob, error) { return parseReport(row) })
	if err != nil {
		problem(w, r, err)
		return
	}
	if jobs == nil {
		jobs = []reportJob{}
	}
	writeJSON(w, 200, jobs)
}

func (a *app) readReport(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	scope, err := a.scope(ctx, r, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	job, err := parseReport(a.db.QueryRow(ctx, "SELECT "+reportFields+" FROM report_jobs WHERE id=$1 AND owner_id=$2", id, scope.Account))
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, 200, job)
}

func canSee(scope access, ids []string) bool {
	members := make(map[string]bool, len(scope.Employees))
	for _, row := range scope.Employees {
		members[row.ID] = true
	}
	for _, id := range ids {
		if !members[id] {
			return false
		}
	}
	return true
}

func mimeReport(format string) string {
	if format == "pdf" {
		return "application/pdf"
	}
	return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
}

func (a *app) downloadReport(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	allowed, err := a.scope(ctx, r, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	var key, format string
	var employees []string
	err = a.db.QueryRow(ctx, `SELECT object_key,format,employee_ids::text[] FROM report_jobs
 WHERE id=$1 AND owner_id=$2 AND state='succeeded' AND expires_at>clock_timestamp()`, id, allowed.Account).Scan(&key, &format, &employees)
	if err != nil {
		problem(w, r, err)
		return
	}
	if !canSee(allowed, employees) {
		problem(w, r, errForbidden)
		return
	}
	file, err := a.reports.client.GetObject(ctx, reportBucket, key, minio.GetObjectOptions{})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer file.Close()
	meta, err := file.Stat()
	if err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Content-Type", mimeReport(format))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=analytics-%s.%s", id, format))
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if _, err = io.Copy(w, file); err != nil && ctx.Err() == nil {
		slog.Warn("Analytics report download interrupted")
	}
}

type claim struct {
	ID, Owner, Format, Lease string
	Filters                  filters
	Attempts                 int
}

func (a *app) reportWorkers(ctx context.Context) {
	var children sync.WaitGroup
	for i := 0; i < a.reports.workers; i++ {
		children.Add(1)
		go func() {
			defer children.Done()
			for ctx.Err() == nil {
				err := a.buildReport(ctx)
				if err == nil {
					continue
				}
				if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
					slog.Warn("Analytics report processing unavailable")
				}
				if !wait(ctx, time.Second) {
					return
				}
			}
		}()
	}
	children.Add(1)
	go func() { defer children.Done(); a.cleanReports(ctx) }()
	children.Wait()
}

func wait(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func (a *app) buildReport(ctx context.Context) error {
	var job claim
	err := a.db.QueryRow(ctx, `WITH candidate AS (
 SELECT id FROM report_jobs WHERE available_at<=clock_timestamp() AND (state='queued' OR state='running' AND lease_until<clock_timestamp())
 ORDER BY available_at,id FOR UPDATE SKIP LOCKED LIMIT 1
 ) UPDATE report_jobs j SET state='running',lease_id=gen_random_uuid(),lease_until=clock_timestamp()+make_interval(secs=>$1),
 attempts=attempts+1,started_at=coalesce(started_at,clock_timestamp()) FROM candidate c WHERE j.id=c.id
 RETURNING j.id::text,j.owner_id::text,j.format,j.lease_id::text,j.filters,j.attempts`, leaseDuration.Seconds()).
		Scan(&job.ID, &job.Owner, &job.Format, &job.Lease, &job.Filters, &job.Attempts)
	if err != nil {
		return err
	}
	if job.Attempts > 4 {
		return a.failJob(ctx, job, "RETRY_EXHAUSTED", false)
	}
	operation, cancel := context.WithTimeout(ctx, leaseDuration-10*time.Second)
	defer cancel()
	code, key, view, err := a.renderJob(operation, job)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return a.failJob(ctx, job, code, code == "DEPENDENCY_UNAVAILABLE" && job.Attempts < 4)
	}
	ids := make([]string, 0, len(view.Employees))
	for _, person := range view.Employees {
		ids = append(ids, person.ID)
	}
	tag, err := a.db.Exec(ctx, `UPDATE report_jobs SET state='succeeded',finished_at=clock_timestamp(),
 expires_at=clock_timestamp()+make_interval(secs=>$4),lease_id=NULL,lease_until=NULL,
 object_key=$3,employee_ids=$5::uuid[],updated_at=$6,error_code=NULL WHERE id=$1 AND lease_id=$2`,
		job.ID, job.Lease, key, a.reports.retention.Seconds(), ids, view.Updated)
	if err == nil && tag.RowsAffected() == 0 {
		return a.reports.client.RemoveObject(ctx, reportBucket, key, minio.RemoveObjectOptions{})
	}
	return err
}

func (a *app) failJob(ctx context.Context, job claim, code string, retry bool) error {
	_, err := a.db.Exec(ctx, `UPDATE report_jobs SET lease_id=NULL,lease_until=NULL,error_code=$3,
 state=CASE WHEN $4 THEN 'queued' ELSE 'failed' END, available_at=clock_timestamp()+make_interval(secs=>$5),
 finished_at=CASE WHEN $4 THEN NULL ELSE clock_timestamp() END WHERE id=$1 AND lease_id=$2`,
		job.ID, job.Lease, code, retry, float64(int64(3)<<job.Attempts))
	return err
}

func (a *app) renderJob(ctx context.Context, job claim) (string, string, overview, error) {
	var empty overview
	allowed, err := a.scope(ctx, nil, job.Owner)
	if errors.Is(err, errForbidden) {
		return "SCOPE_REVOKED", "", empty, err
	}
	if err != nil {
		return "DEPENDENCY_UNAVAILABLE", "", empty, err
	}
	at := time.Now()
	view, err := a.overview(ctx, allowed, job.Filters, at)
	if errors.Is(err, errForbidden) {
		return "SCOPE_REVOKED", "", empty, err
	}
	if err != nil {
		return "DEPENDENCY_UNAVAILABLE", "", empty, err
	}
	if view.Partial {
		return "DEPENDENCY_UNAVAILABLE", "", empty, errors.New("projection incomplete")
	}
	if len(view.Employees) > 10000 {
		return "REPORT_TOO_LARGE", "", empty, errInput
	}
	body, err := renderReport(job.Format, a.reports.font, view, at)
	if err != nil {
		return "RENDER_FAILED", "", empty, err
	}
	allowed, err = a.scope(ctx, nil, job.Owner)
	if errors.Is(err, errForbidden) {
		return "SCOPE_REVOKED", "", empty, err
	}
	if err != nil {
		return "DEPENDENCY_UNAVAILABLE", "", empty, err
	}
	ids := make([]string, 0, len(view.Employees))
	for _, p := range view.Employees {
		ids = append(ids, p.ID)
	}
	if !canSee(allowed, ids) {
		return "SCOPE_REVOKED", "", empty, errForbidden
	}
	key := "analytics/" + job.ID + "/" + job.Lease + "." + job.Format
	_, err = a.reports.client.PutObject(ctx, reportBucket, key, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{ContentType: mimeReport(job.Format)})
	return "DEPENDENCY_UNAVAILABLE", key, view, err
}

func (a *app) cleanReports(ctx context.Context) {
	for ctx.Err() == nil {
		operation, cancel := context.WithTimeout(ctx, 40*time.Second)
		err := a.removeExpired(operation)
		cancel()
		if err != nil && ctx.Err() == nil {
			slog.Warn("Analytics report cleanup unavailable")
		}
		if !wait(ctx, time.Minute) {
			return
		}
	}
}

func (a *app) removeExpired(ctx context.Context) error {
	rows, err := a.db.Query(ctx, "SELECT id::text,object_key FROM report_jobs WHERE object_key IS NOT NULL AND expires_at<=clock_timestamp() ORDER BY expires_at LIMIT 200")
	if err != nil {
		return err
	}
	type expired struct{ id, key string }
	expiredJobs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (expired, error) {
		var e expired
		err := row.Scan(&e.id, &e.key)
		return e, err
	})
	if err != nil {
		return err
	}
	for _, job := range expiredJobs {
		if err = a.reports.client.RemoveObject(ctx, reportBucket, job.key, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
		if _, err = a.db.Exec(ctx, "UPDATE report_jobs SET object_key=NULL,state='failed',error_code='EXPIRED' WHERE id=$1 AND object_key=$2", job.id, job.key); err != nil {
			return err
		}
	}
	for object := range a.reports.client.ListObjects(ctx, reportBucket, minio.ListObjectsOptions{Prefix: "analytics/", Recursive: true}) {
		if object.Err != nil {
			return object.Err
		}
		if object.LastModified.After(time.Now().Add(-max(a.reports.retention, 2*leaseDuration))) {
			continue
		}
		parts := strings.Split(object.Key, "/")
		if len(parts) != 3 || !uuid(parts[1]) {
			continue
		}
		var retained bool
		err = a.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM report_jobs WHERE id=$1 AND object_key=$2 AND expires_at>clock_timestamp())", parts[1], object.Key).Scan(&retained)
		if err != nil {
			return err
		}
		if !retained {
			if err = a.reports.client.RemoveObject(ctx, reportBucket, object.Key, minio.RemoveObjectOptions{}); err != nil {
				return err
			}
		}
	}
	return nil
}
