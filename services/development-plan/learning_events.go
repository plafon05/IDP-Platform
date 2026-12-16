package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/development-plan/internal/domain"
)

func (a *app) applyLearningResult(ctx context.Context, tx pgx.Tx, event envelope) error {
	var in struct {
		Source     string    `json:"source_id"`
		Course     string    `json:"course_id"`
		Employee   string    `json:"employee_id"`
		Result     string    `json:"result_id"`
		Completed  *bool     `json:"completed"`
		At         time.Time `json:"result_at"`
		Score      *int      `json:"score"`
		Assignment *string   `json:"assignment_id"`
		Revision   int64     `json:"revision"`
	}
	if json.Unmarshal(event.Payload, &in) != nil || in.Employee != event.Aggregate || in.Revision != event.Version ||
		in.Completed == nil || in.Source == "" || in.Course == "" || in.Result == "" || in.At.IsZero() ||
		in.Score != nil && (*in.Score < 0 || *in.Score > 100000) {
		return errInput
	}
	rows, err := tx.Query(ctx, "SELECT id::text FROM plans WHERE employee_id=$1 AND status='active' ORDER BY id FOR UPDATE", in.Employee)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, id := range ids {
		p, err := loadPlan(ctx, tx, id, false)
		if err != nil {
			return err
		}
		tasks := tasksOf(&p.Content)
		for _, stage := range p.Content.Stages {
			for _, value := range stage.Tasks {
				task := tasks[value.ID]
				if task.Criterion != "lms_result" || task.Course == nil || task.Course.Source != in.Source || task.Course.ID != in.Course ||
					task.Status == "completed" || task.Status == "on_review" || task.EligibleFrom == nil || in.At.Before(*task.EligibleFrom) ||
					task.DueAt == nil || in.At.After(*task.DueAt) ||
					task.Course.Assignment != "" && (in.Assignment == nil || *in.Assignment != task.Course.Assignment) {
					continue
				}
				var evidence string
				err = tx.QueryRow(ctx, `INSERT INTO lms_task_matches(plan_id,task_id,source_id,result_id,revision)
 SELECT $1,$2,$3,$4,$5 WHERE NOT EXISTS(SELECT 1 FROM lms_task_matches WHERE plan_id=$1 AND task_id=$2 AND source_id=$3 AND result_id=$4 AND revision>=$5)
 RETURNING evidence_id::text`, id, task.ID, in.Source, in.Result, in.Revision).Scan(&evidence)
				if err == pgx.ErrNoRows {
					continue
				}
				if err != nil {
					return err
				}
				task.ResultID, task.ResultScore = evidence, in.Score
				task.Status = domain.Completion(*task, domain.TaskResult{Source: "lms_result", Completed: *in.Completed, Score: in.Score})
				_, err = tx.Exec(ctx, `INSERT INTO task_results(id,plan_id,task_id,author_id,body,attachments)
 VALUES($1,$2,$3,$4,$5,'[]')`, evidence, id, task.ID, p.Employee, string(event.Payload))
				if err != nil {
					return err
				}
				local := event
				// Each task gets its own immutable evidence ID, including multiple matches in one plan.
				local.ID = evidence
				if err = a.recordExternal(ctx, tx, local, &p, task, "lms"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
