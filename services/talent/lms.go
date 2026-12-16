package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/talent/internal/infrastructure/lms"
)

func configuredLMS() (*lms.Client, error) {
	source := os.Getenv("LMS_SOURCE_ID")
	if source == "" {
		return nil, nil
	}
	timeout, err := time.ParseDuration(os.Getenv("LMS_TIMEOUT"))
	if err != nil {
		return nil, err
	}
	interval, err := time.ParseDuration(os.Getenv("LMS_INTERVAL"))
	if err != nil {
		return nil, err
	}
	return lms.New(lms.Config{Source: source, CoursesURL: os.Getenv("LMS_COURSES_URL"), ResultsURL: os.Getenv("LMS_RESULTS_URL"),
		Token: os.Getenv("LMS_TOKEN"), Interval: interval}, nil, timeout)
}

func (a *app) syncLMS(ctx context.Context) {
	for ctx.Err() == nil {
		for _, feed := range []string{"courses", "results"} {
			for page := 0; page < 100 && ctx.Err() == nil; page++ {
				more, err := a.lmsPage(ctx, feed)
				if err != nil && ctx.Err() == nil {
					slog.Warn("LMS synchronization pending", "feed", feed)
					status, stop := context.WithTimeout(ctx, 3*time.Second)
					_, writeErr := a.db.Exec(status, `INSERT INTO lms_sync_state(source_id,feed,last_error) VALUES($1,$2,$3)
 ON CONFLICT(source_id,feed) DO UPDATE SET last_error=excluded.last_error`, a.lms.Source, feed, err.Error())
					stop()
					if writeErr != nil {
						slog.Warn("LMS synchronization status unavailable")
					}
				}
				if err != nil || !more {
					break
				}
			}
		}
		pause(ctx, a.lms.Interval)
	}
}

func (a *app) lmsPage(ctx context.Context, feed string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return false, errors.New("database_unavailable")
	}
	defer tx.Rollback(ctx)
	var locked bool
	err = tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock(hashtextextended($1,0))", "lms:"+a.lms.Source+":"+feed).Scan(&locked)
	if err != nil {
		return false, errors.New("database_unavailable")
	}
	if !locked {
		return false, nil
	}
	var cursor string
	err = tx.QueryRow(ctx, "SELECT coalesce((SELECT cursor FROM lms_sync_state WHERE source_id=$1 AND feed=$2),'')", a.lms.Source, feed).Scan(&cursor)
	if err != nil {
		return false, errors.New("database_unavailable")
	}
	var next string
	switch feed {
	case "courses":
		page, err := lms.Fetch[lms.Course](ctx, a.lms, a.lms.CoursesURL, cursor)
		if err != nil {
			return false, err
		}
		next = *page.Next
		for _, item := range page.Items {
			if !lms.Identifier(item.ID) || !textValid(item.Title, 300) || len(item.URL) > 2000 || !lms.HTTPS(item.URL) || item.Revision < 1 || item.Active == nil {
				return false, errors.New("invalid LMS course")
			}
			_, err = tx.Exec(ctx, `INSERT INTO lms_courses(source_id,course_id,title,url,revision,active) VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(source_id,course_id) DO UPDATE SET title=excluded.title,url=excluded.url,revision=excluded.revision,active=excluded.active
 WHERE lms_courses.revision<excluded.revision`, a.lms.Source, item.ID, item.Title, item.URL, item.Revision, item.Active)
			if err != nil {
				return false, errors.New("course persistence failed")
			}
		}
	case "results":
		page, err := lms.Fetch[lms.Result](ctx, a.lms, a.lms.ResultsURL, cursor)
		if err != nil {
			return false, err
		}
		next = *page.Next
		for _, item := range page.Items {
			if !lms.Identifier(item.ID) || !lms.Identifier(item.CourseID) || !lms.Identifier(item.Employee) || item.Revision < 1 ||
				item.At.IsZero() || item.At.After(time.Now()) || item.Completed == nil ||
				item.Score != nil && (*item.Score < 0 || *item.Score > 100000) || item.Assignment != nil && !lms.Identifier(*item.Assignment) {
				return false, errors.New("invalid LMS result")
			}
			_, err = tx.Exec(ctx, `INSERT INTO lms_results(source_id,result_id,course_id,external_id,revision,completed,result_at,score,assignment_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) ON CONFLICT(source_id,result_id) DO UPDATE SET revision=excluded.revision,
 completed=excluded.completed,result_at=excluded.result_at,score=excluded.score,assignment_id=excluded.assignment_id
 WHERE lms_results.revision<excluded.revision AND lms_results.course_id=excluded.course_id AND lms_results.external_id=excluded.external_id
 `, a.lms.Source, item.ID, item.CourseID, item.Employee, item.Revision, item.Completed, item.At, item.Score, item.Assignment)
			if err != nil {
				return false, errors.New("result persistence failed")
			}
		}
		if err = a.publishLMSResults(ctx, tx); err != nil {
			return false, errors.New("result publication failed")
		}
	}
	_, err = tx.Exec(ctx, `INSERT INTO lms_sync_state(source_id,feed,cursor,last_success) VALUES($1,$2,$3,clock_timestamp())
 ON CONFLICT(source_id,feed) DO UPDATE SET cursor=excluded.cursor,last_success=excluded.last_success,last_error=NULL`, a.lms.Source, feed, next)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return false, errors.New("database_unavailable")
	}
	return next != cursor, nil
}

func (a *app) publishLMSResults(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `WITH candidates AS (
 SELECT r.*,m.employee_id FROM lms_results r JOIN lms_employee_mappings m USING(source_id,external_id)
 WHERE r.source_id=$1 AND NOT EXISTS(SELECT 1 FROM lms_result_publications p WHERE p.source_id=r.source_id
 AND p.result_id=r.result_id AND p.revision=r.revision AND p.employee_id=m.employee_id) ORDER BY r.result_at,r.result_id LIMIT 500
 ), fresh AS (
 INSERT INTO lms_result_publications(source_id,result_id,revision,employee_id)
 SELECT source_id,result_id,revision,employee_id FROM candidates ON CONFLICT DO NOTHING RETURNING *
 ) INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,correlation_id)
 SELECT gen_random_uuid(),'talent.lms_result_updated.v1',c.employee_id,c.revision,1,clock_timestamp(),
 jsonb_build_object('source_id',c.source_id,'course_id',c.course_id,'employee_id',c.employee_id,'result_id',c.result_id,
 'completed',c.completed,'result_at',c.result_at,'score',c.score,'assignment_id',c.assignment_id,'revision',c.revision),gen_random_uuid()
 FROM candidates c JOIN fresh f USING(source_id,result_id,revision,employee_id)`, a.lms.Source)
	return err
}

func (a *app) learningCatalog(w http.ResponseWriter, r *http.Request, _ access) {
	var body json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(to_jsonb(c) || jsonb_build_object('competency_ids',
 ARRAY(SELECT competency_id FROM lms_course_competencies m WHERE m.source_id=c.source_id AND m.course_id=c.course_id ORDER BY competency_id))
 ORDER BY c.title,c.source_id,c.course_id),'[]') FROM (SELECT * FROM lms_courses WHERE active ORDER BY title,source_id,course_id LIMIT 500)c`).Scan(&body)
	if err != nil {
		problem(w, r, err)
		return
	}
	status, err := a.learningStatus(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"connected": a.lms != nil, "status": status, "courses": body, "source_id": a.learningSource(), "configuration_error": a.lmsConfigError})
}

func (a *app) learningStatus(ctx context.Context) (json.RawMessage, error) {
	var status json.RawMessage
	err := a.db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(s)-'cursor' ORDER BY source_id,feed),'[]') FROM lms_sync_state s`).Scan(&status)
	return status, err
}

func (a *app) learningMapping(w http.ResponseWriter, r *http.Request, _ access) {
	var in struct {
		Source   string `json:"source_id"`
		External string `json:"external_id"`
	}
	if !input(w, r, &in) {
		return
	}
	if a.lms == nil || in.Source != a.lms.Source || !lms.Identifier(in.External) || !uuid(r.PathValue("id")) {
		problem(w, r, errInput)
		return
	}
	// A provider employee ID is bound permanently to prevent re-attributing historical learning.
	var id string
	err := a.db.QueryRow(r.Context(), `INSERT INTO lms_employee_mappings(source_id,external_id,employee_id) VALUES($1,$2,$3)
 ON CONFLICT(source_id,external_id) DO UPDATE SET employee_id=excluded.employee_id WHERE excluded.employee_id=lms_employee_mappings.employee_id
 RETURNING employee_id::text`, in.Source, in.External, r.PathValue("id")).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errConflict
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]string{"employee_id": id})
}

func (a *app) learningCourseMapping(w http.ResponseWriter, r *http.Request, _ access) {
	var in struct {
		Source       string   `json:"source_id"`
		Course       string   `json:"course_id"`
		Competencies []string `json:"competency_ids"`
	}
	if !input(w, r, &in) {
		return
	}
	if !lms.Identifier(in.Source) || !lms.Identifier(in.Course) || len(in.Competencies) > 200 {
		problem(w, r, errInput)
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var id string
	err = tx.QueryRow(ctx, "SELECT course_id FROM lms_courses WHERE source_id=$1 AND course_id=$2 FOR UPDATE", in.Source, in.Course).Scan(&id)
	if err == nil {
		_, err = tx.Exec(ctx, "DELETE FROM lms_course_competencies WHERE source_id=$1 AND course_id=$2", in.Source, in.Course)
	}
	for _, competency := range in.Competencies {
		if err != nil {
			break
		}
		if !uuid(competency) {
			err = errInput
			break
		}
		_, err = tx.Exec(ctx, "INSERT INTO lms_course_competencies(source_id,course_id,competency_id) VALUES($1,$2,$3) ON CONFLICT DO NOTHING",
			in.Source, in.Course, strings.ToLower(competency))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]string{"course_id": id})
}

func (a *app) learningSource() string {
	if a.lms == nil {
		return ""
	}
	return a.lms.Source
}

func (a *app) personLearning(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanSelf && !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(items) ORDER BY result_at DESC,source_id,result_id),'[]') FROM (
 SELECT r.source_id,r.course_id,r.result_id,r.completed,r.result_at,r.score,c.title,c.url
 FROM lms_results r JOIN lms_employee_mappings m USING(source_id,external_id)
 JOIN lms_courses c USING(source_id,course_id) WHERE m.employee_id=$1 ORDER BY r.result_at DESC,r.source_id,r.result_id LIMIT 200
 ) items`, r.PathValue("employee")).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}
