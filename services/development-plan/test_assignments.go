package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/development-plan/internal/domain"
)

func tasksOf(content *domain.Content) map[string]*domain.Task {
	result := map[string]*domain.Task{}
	for i := range content.Stages {
		for j := range content.Stages[i].Tasks {
			task := &content.Stages[i].Tasks[j]
			result[task.ID] = task
		}
	}
	return result
}

func validateTestVersions(ctx context.Context, tx pgx.Tx, content domain.Content, prior *domain.Content, actor string) error {
	previous := map[string]*domain.Task{}
	if prior != nil {
		previous = tasksOf(prior)
	}
	for _, stage := range content.Stages {
		for _, task := range stage.Tasks {
			if task.Criterion != "test_result" {
				continue
			}
			if old := previous[task.ID]; old != nil && strings.EqualFold(old.TestVersion, task.TestVersion) {
				continue
			}
			var allowed bool
			err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM test_version_projection WHERE id=$1 AND (owner_id=$2 OR published))", task.TestVersion, actor).Scan(&allowed)
			if err != nil {
				return err
			}
			if !allowed {
				return errInput
			}
		}
	}
	return nil
}

type testAssignment struct {
	ID       string    `json:"assignment_id"`
	Employee string    `json:"employee_id"`
	Actor    string    `json:"assigned_by"`
	Version  string    `json:"test_version_id"`
	Deadline time.Time `json:"deadline"`
	Duration int       `json:"duration"`
	Revision int64     `json:"task_revision"`
	Plan     string    `json:"plan_id"`
	Task     string    `json:"task_id"`
}

func syncTestAssignments(r *http.Request, tx pgx.Tx, p *plan, actor string) error {
	ctx := r.Context()
	tasks := tasksOf(&p.Content)
	rows, err := tx.Query(ctx, `SELECT id::text,task_id::text,test_version_id::text,revision,deadline,duration
 FROM plan_test_assignments WHERE plan_id=$1 AND active ORDER BY task_id`, p.ID)
	if err != nil {
		return err
	}
	active, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (testAssignment, error) {
		item := testAssignment{Employee: p.Employee, Actor: actor, Plan: p.ID}
		err := row.Scan(&item.ID, &item.Task, &item.Version, &item.Revision, &item.Deadline, &item.Duration)
		return item, err
	})
	if err != nil {
		return err
	}
	retained := map[string]bool{}
	for _, assignment := range active {
		task := tasks[assignment.Task]
		if p.Status != "active" || task == nil || task.Criterion != "test_result" || task.TestVersion != assignment.Version || task.AssignmentID == "" {
			assignment.Revision++
			_, err = tx.Exec(ctx, "UPDATE plan_test_assignments SET active=false,revision=$2 WHERE id=$1", assignment.ID, assignment.Revision)
			if err == nil {
				err = enqueue(ctx, tx, r, "development.test_assignment_cancelled.v1", assignment.ID, assignment.Revision, assignment)
			}
		} else {
			retained[assignment.Task] = true
			if task.ResultID == "" && (!assignment.Deadline.Equal(task.DueAt.Truncate(time.Microsecond)) || task.Duration != assignment.Duration) {
				assignment.Revision++
				assignment.Deadline = *task.DueAt
				assignment.Duration = task.Duration
				_, err = tx.Exec(ctx, "UPDATE plan_test_assignments SET revision=$2,deadline=$3,duration=$4,state='preparing' WHERE id=$1", assignment.ID, assignment.Revision, assignment.Deadline, assignment.Duration)
				if err == nil {
					err = enqueue(ctx, tx, r, "development.test_assignment_updated.v1", assignment.ID, assignment.Revision, assignment)
				}
				task.AssignmentState = "preparing"
				task.AssignmentError = ""
			}
		}
		if err != nil {
			return err
		}
	}
	if p.Status != "active" {
		return nil
	}
	for _, stage := range p.Content.Stages {
		for _, value := range stage.Tasks {
			task := tasks[value.ID]
			if task.Criterion != "test_result" || retained[task.ID] {
				continue
			}
			assignment := testAssignment{Employee: p.Employee, Actor: actor, Plan: p.ID, Task: task.ID, Version: task.TestVersion,
				Deadline: *task.DueAt, Duration: task.Duration, Revision: 1}
			err = tx.QueryRow(ctx, `INSERT INTO plan_test_assignments(plan_id,task_id,test_version_id,revision,deadline,duration)
 VALUES($1,$2,$3,$4,$5,$6) RETURNING id::text`, p.ID, task.ID, task.TestVersion, assignment.Revision, assignment.Deadline, assignment.Duration).Scan(&assignment.ID)
			if err != nil {
				return err
			}
			task.AssignmentID, task.AssignmentState = assignment.ID, "preparing"
			if err = enqueue(ctx, tx, r, "development.test_assignment_requested.v1", assignment.ID, assignment.Revision, assignment); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *app) applyTestEvent(ctx context.Context, tx pgx.Tx, event envelope) error {
	if event.Type == "talent.test_version_available.v1" || event.Type == "talent.test_version_access_changed.v1" {
		var v struct {
			ID        string `json:"test_version_id"`
			Owner     string `json:"owner_id"`
			Template  string `json:"template_id"`
			Published *bool  `json:"published"`
		}
		if json.Unmarshal(event.Payload, &v) != nil || v.ID != event.Aggregate || !uuid(v.Template) || !uuid(v.Owner) || v.Published == nil {
			return errInput
		}
		_, err := tx.Exec(ctx, `INSERT INTO test_version_projection(id,owner_id,published,revision) VALUES($1,$2,$3,$4)
 ON CONFLICT(id) DO UPDATE SET published=excluded.published,revision=excluded.revision WHERE test_version_projection.revision<excluded.revision`, v.ID, v.Owner, *v.Published, event.Version)
		return err
	}
	var v struct {
		testAssignment
		Result    string `json:"result_id"`
		Score     *int   `json:"score"`
		Completed bool   `json:"completed"`
		Reason    string `json:"reason"`
	}
	if json.Unmarshal(event.Payload, &v) != nil || v.ID != event.Aggregate || !uuid(v.Plan) || !uuid(v.Task) || !uuid(v.Employee) ||
		!uuid(v.Version) || v.Revision != event.Version {
		return errInput
	}
	if event.Type == "talent.test_result_finalized.v1" && (!uuid(v.Result) || !v.Completed || v.Score != nil && (*v.Score < 0 || *v.Score > 100000)) ||
		event.Type == "talent.test_assignment_rejected.v1" && v.Reason != "version_unavailable" {
		return errInput
	}
	p, err := loadPlan(ctx, tx, v.Plan, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	task := tasksOf(&p.Content)[v.Task]
	if p.Status != "active" || p.Employee != v.Employee || task == nil || task.AssignmentID != v.ID || task.TestVersion != v.Version {
		return nil
	}
	var state string
	var result *string
	err = tx.QueryRow(ctx, `SELECT state,result_id::text FROM plan_test_assignments WHERE id=$1 AND active AND revision=$2`, v.ID, v.Revision).Scan(&state, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if result != nil || state == "rejected" {
		return nil
	}
	switch event.Type {
	case "talent.test_assignment_created.v1":
		if state == "ready" {
			return nil
		}
		task.AssignmentState = "ready"
	case "talent.test_assignment_rejected.v1":
		task.AssignmentState = "rejected"
		task.AssignmentError = v.Reason
	case "talent.test_result_finalized.v1":
		if task.Status == "completed" || task.Status == "on_review" {
			return nil
		}
		task.AssignmentState = "finished"
		task.Status = domain.Completion(*task, domain.TaskResult{Source: "test_result", Completed: v.Completed, Score: v.Score})
		task.ResultID = v.Result
		result = &v.Result
		if v.Score != nil {
			task.ResultScore = v.Score
		}
		_, err = tx.Exec(ctx, `INSERT INTO task_results(id,plan_id,task_id,author_id,body,attachments)
 VALUES($1,$2,$3,$4,$5,'[]')`, v.Result, p.ID, task.ID, p.Employee, string(event.Payload))
		if err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, "UPDATE plan_test_assignments SET state=$2,result_id=$3 WHERE id=$1", v.ID, task.AssignmentState, result)
	if err != nil {
		return err
	}
	return a.recordExternal(ctx, tx, event, &p, task, "test")
}

func (a *app) recordExternal(ctx context.Context, tx pgx.Tx, event envelope, p *plan, task *domain.Task, source string) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-Request-ID", event.CorrelationID)
	p.Revision++
	return a.record(ctx, tx, r, p, command{ID: event.ID, Action: "submit", Reason: source}, task, p.Author, event.ID)
}
