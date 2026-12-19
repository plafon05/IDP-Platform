package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	testform "idp-platform/talent/internal/domain/testing"
)

type testAssignment struct {
	ID           string    `json:"assignment_id"`
	Title        string    `json:"title"`
	Instructions string    `json:"instructions"`
	Employee     string    `json:"employee_id"`
	Actor        string    `json:"assigned_by"`
	Version      string    `json:"test_version_id"`
	Deadline     time.Time `json:"deadline"`
	Duration     int       `json:"duration"`
	Revision     int64     `json:"task_revision"`
	Plan         *string   `json:"plan_id"`
	Task         *string   `json:"task_id"`
	Cancelled    bool      `json:"cancelled"`
}

func (a *app) assignTest(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	var in struct {
		ID       string    `json:"request_id"`
		Version  string    `json:"test_version_id"`
		Deadline time.Time `json:"deadline"`
		Duration int       `json:"duration"`
	}
	if !input(w, r, &in) {
		return
	}
	if !uuid(in.ID) || !uuid(in.Version) || in.Deadline.IsZero() || in.Duration < 1 || in.Duration > 604800 {
		problem(w, r, errInput)
		return
	}
	ctx, employee := r.Context(), r.PathValue("employee")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", in.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	var same bool
	err = tx.QueryRow(ctx, `SELECT employee_id=$2 AND assigned_by=$3 AND test_version_id=$4 AND deadline=$5 AND duration=$6 AND plan_id IS NULL
 FROM test_assignments WHERE id=$1`, in.ID, employee, actor.ActorID, in.Version, in.Deadline, in.Duration).Scan(&same)
	if err == nil {
		if !same {
			problem(w, r, errConflict)
			return
		}
		respond(w, 200, map[string]string{"assignment_id": in.ID})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		problem(w, r, err)
		return
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO test_assignments(id,employee_id,assigned_by,test_version_id,deadline,duration)
 SELECT $1,$2,$3,v.id,$5,$6 FROM test_versions v JOIN test_templates t ON t.id=v.template_id
 WHERE v.id=$4 AND (t.owner_id=$3 OR t.published AND t.version=v.version) AND $5>clock_timestamp()
 RETURNING id::text`, in.ID, employee, actor.ActorID, in.Version, in.Deadline, in.Duration).Scan(&id)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]string{"assignment_id": id})

}

func (a *app) listTestAssignments(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanSelf && !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	page, size, err := testPagination(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	var body json.RawMessage
	err = a.db.QueryRow(r.Context(), `WITH filtered AS (
 SELECT a.id AS assignment_id,a.plan_id,a.task_id,a.test_version_id,a.duration,a.deadline,a.cancelled,v.title,
 t.started_at,t.submitted_at,t.finalized_at,t.score
 FROM test_assignments a JOIN test_versions v ON v.id=a.test_version_id
 LEFT JOIN test_attempts t ON t.assignment_id=a.id WHERE a.employee_id=$1
 ), items AS (SELECT * FROM filtered ORDER BY deadline DESC,assignment_id LIMIT $2 OFFSET $3)
 SELECT jsonb_build_object('items',COALESCE((SELECT jsonb_agg(to_jsonb(items) ORDER BY deadline DESC,assignment_id) FROM items),'[]'),
 'total',(SELECT count(*) FROM filtered),'page',$4::integer,'page_size',$2::integer)`,
		r.PathValue("employee"), size, (page-1)*size, page).Scan(&body)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, body)
}

type testAttempt struct {
	ID        string     `json:"id"`
	Started   time.Time  `json:"started_at"`
	Submitted *time.Time `json:"submitted_at"`
	Finalized *time.Time `json:"finalized_at"`
	Score     *int       `json:"score"`
}

func loadTest(ctx context.Context, tx pgx.Tx, employee, id string, lock bool) (testAssignment, []testform.Question, testAttempt, error) {
	var a testAssignment
	var form []testform.Question
	var attempt testAttempt
	sql := `SELECT a.id::text,a.employee_id::text,a.assigned_by::text,a.test_version_id::text,a.deadline,a.duration,
 a.revision,a.plan_id::text,a.task_id::text,a.cancelled,v.form,v.title,v.instructions FROM test_assignments a JOIN test_versions v ON v.id=a.test_version_id
 WHERE a.id=$1 AND a.employee_id=$2`
	if lock {
		sql += " FOR UPDATE OF a"
	}
	err := tx.QueryRow(ctx, sql, id, employee).Scan(&a.ID, &a.Employee, &a.Actor, &a.Version, &a.Deadline, &a.Duration,
		&a.Revision, &a.Plan, &a.Task, &a.Cancelled, &form, &a.Title, &a.Instructions)
	if err != nil {
		return a, nil, attempt, err
	}
	err = tx.QueryRow(ctx, "SELECT id::text,started_at,submitted_at,finalized_at,score FROM test_attempts WHERE assignment_id=$1", id).
		Scan(&attempt.ID, &attempt.Started, &attempt.Submitted, &attempt.Finalized, &attempt.Score)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return a, form, attempt, err
}

func (a *app) getTestAssignment(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanSelf && !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	assignment, form, attempt, err := loadTest(ctx, tx, r.PathValue("employee"), id, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	result := map[string]any{"assignment": assignment, "attempt": attempt}
	if actor.CanSelf {
		form = testform.ForParticipant(form)
		if attempt.ID == "" || assignment.Cancelled {
			form = nil
		}
	}
	result["form"] = form
	if actor.CanAssess && attempt.Submitted != nil {
		var answers json.RawMessage
		err = tx.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(a)-'attempt_id' ORDER BY question),'[]') FROM test_answers a WHERE attempt_id=$1`, attempt.ID).Scan(&answers)
		if err != nil {
			problem(w, r, err)
			return
		}
		result["answers"] = answers
	}
	respond(w, 200, result)
}

func (a *app) runTest(w http.ResponseWriter, r *http.Request, actor access) {
	id, action := r.PathValue("id"), r.PathValue("action")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	var in struct {
		Answers []testform.Answer `json:"answers"`
		Points  map[int]int       `json:"points"`
	}
	switch action {
	case "start", "submit":
		if !actor.CanSelf {
			problem(w, r, errForbidden)
			return
		}
	case "grade", "cancel":
		if !actor.CanAssess {
			problem(w, r, errForbidden)
			return
		}
	default:
		problem(w, r, errInput)
		return
	}
	if !input(w, r, &in) {
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	assignment, form, attempt, err := loadTest(ctx, tx, r.PathValue("employee"), id, true)
	if err != nil {
		problem(w, r, err)
		return
	}
	var now time.Time
	err = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now)
	if err == nil {
		switch {
		case action == "cancel" && assignment.Plan == nil:
			_, err = tx.Exec(ctx, "UPDATE test_assignments SET cancelled=true WHERE id=$1", id)
		case assignment.Cancelled:
			err = errConflict
		case action == "start" && attempt.ID != "" && attempt.Submitted == nil:
			if !now.Before(attempt.Started.Add(time.Duration(assignment.Duration)*time.Second)) || !now.Before(assignment.Deadline) {
				err = errConflict
			}
		case action == "start" && attempt.ID == "" && now.Before(assignment.Deadline):
			err = tx.QueryRow(ctx, "INSERT INTO test_attempts(assignment_id,started_at) VALUES($1,$2) RETURNING id::text,started_at", id, now).Scan(&attempt.ID, &attempt.Started)
		case action == "submit" && attempt.Submitted != nil:
			err = replaySubmission(ctx, tx, attempt.ID, in.Answers, len(form))
		case action == "submit" && attempt.ID != "" && attempt.Submitted == nil && now.Before(assignment.Deadline) && now.Before(attempt.Started.Add(time.Duration(assignment.Duration)*time.Second)):
			err = submitTest(ctx, tx, &attempt, form, in.Answers, now)
		case action == "grade" && attempt.Submitted != nil:
			err = gradeTest(ctx, tx, attempt.ID, form, in.Points)
		default:
			err = errConflict
		}
	}
	if err == nil && attempt.Finalized == nil && (action == "submit" || action == "grade") {
		err = finalizeTest(r, tx, assignment, &attempt, form, now)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, attempt)
}

func submitTest(ctx context.Context, tx pgx.Tx, attempt *testAttempt, form []testform.Question, answers []testform.Answer, now time.Time) error {
	if len(answers) != len(form) {
		return errInput
	}
	batch := &pgx.Batch{}
	for i, answer := range answers {
		points, err := testform.Grade(form[i], answer)
		if err != nil {
			return errInput
		}
		batch.Queue("INSERT INTO test_answers(attempt_id,question,answer,points) VALUES($1,$2,$3,$4)", attempt.ID, i, answer, points)
	}
	batch.Queue("UPDATE test_attempts SET submitted_at=$2 WHERE id=$1", attempt.ID, now)
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	attempt.Submitted = &now
	return nil
}

func replaySubmission(ctx context.Context, tx pgx.Tx, attempt string, answers []testform.Answer, count int) error {
	if len(answers) != count {
		return errConflict
	}
	var same bool
	err := tx.QueryRow(ctx, `SELECT count(*)=$3 FROM test_answers stored
 JOIN jsonb_array_elements($2::jsonb) WITH ORDINALITY incoming(answer,position)
 ON stored.question=incoming.position-1 AND stored.answer=incoming.answer WHERE stored.attempt_id=$1`, attempt, answers, count).Scan(&same)
	if err != nil {
		return err
	}
	if !same {
		return errConflict
	}
	return nil
}

func gradeTest(ctx context.Context, tx pgx.Tx, attempt string, form []testform.Question, points map[int]int) error {
	if len(points) == 0 {
		return errInput
	}
	for question, value := range points {
		if question < 0 || question >= len(form) || form[question].Kind != "open" || value < 0 || value > form[question].Points {
			return errInput
		}
		tag, err := tx.Exec(ctx, "UPDATE test_answers SET points=$3 WHERE attempt_id=$1 AND question=$2 AND points IS NULL", attempt, question, value)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			var same bool
			err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM test_answers WHERE attempt_id=$1 AND question=$2 AND points=$3)", attempt, question, value).Scan(&same)
			if err != nil {
				return err
			}
			if !same {
				return errConflict
			}
		}
	}
	return nil
}

func finalizeTest(r *http.Request, tx pgx.Tx, assignment testAssignment, attempt *testAttempt, form []testform.Question, now time.Time) error {
	ctx := r.Context()
	var score int
	var pending int
	err := tx.QueryRow(ctx, "SELECT coalesce(sum(points),0),count(*) FILTER (WHERE points IS NULL) FROM test_answers WHERE attempt_id=$1", attempt.ID).Scan(&score, &pending)
	if err != nil || pending > 0 {
		return err
	}
	var scored *int
	for _, q := range form {
		if q.Points > 0 {
			scored = &score
			break
		}
	}
	_, err = tx.Exec(ctx, "UPDATE test_attempts SET finalized_at=$2,score=$3 WHERE id=$1", attempt.ID, now, scored)
	if err != nil {
		return err
	}
	attempt.Finalized, attempt.Score = &now, scored
	if assignment.Plan == nil {
		return nil
	}
	return enqueueTestResult(r, tx, assignment, *attempt)
}

func enqueueTestResult(r *http.Request, tx pgx.Tx, assignment testAssignment, attempt testAttempt) error {
	return enqueue(r.Context(), tx, r, "talent.test_result_finalized.v1", assignment.ID, assignment.Revision, map[string]any{
		"assignment_id": assignment.ID, "employee_id": assignment.Employee, "plan_id": assignment.Plan, "task_id": assignment.Task,
		"test_version_id": assignment.Version, "task_revision": assignment.Revision, "result_id": attempt.ID,
		"completed": true, "score": attempt.Score, "finalized_at": attempt.Finalized,
	})
}
