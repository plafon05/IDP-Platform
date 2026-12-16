package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

func applyTestAssignment(ctx context.Context, tx pgx.Tx, event envelope) error {
	var in testAssignment
	if json.Unmarshal(event.Payload, &in) != nil || in.ID != event.Aggregate || in.Revision != event.Version || !uuid(in.Employee) ||
		!uuid(in.Actor) || !uuid(in.Version) || in.Plan == nil || in.Task == nil || !uuid(*in.Plan) || !uuid(*in.Task) ||
		in.Deadline.IsZero() || in.Duration < 1 || in.Duration > 604800 {
		return errInput
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-Request-ID", event.CorrelationID)
	in.Cancelled = event.Type == "development.test_assignment_cancelled.v1"
	tag, err := tx.Exec(ctx, `INSERT INTO test_assignment_receipts(id,plan_id,task_id,employee_id,test_version_id,revision,cancelled)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,cancelled=excluded.cancelled
 WHERE NOT test_assignment_receipts.cancelled AND test_assignment_receipts.revision<excluded.revision
 AND test_assignment_receipts.plan_id=excluded.plan_id AND test_assignment_receipts.task_id=excluded.task_id
 AND test_assignment_receipts.employee_id=excluded.employee_id AND test_assignment_receipts.test_version_id=excluded.test_version_id`,
		in.ID, in.Plan, in.Task, in.Employee, in.Version, in.Revision, in.Cancelled)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO test_assignments(id,employee_id,assigned_by,test_version_id,deadline,duration,revision,plan_id,task_id,cancelled)
 SELECT $1,$2,$3,id,$5,$6,$7,$8,$9,$10 FROM test_versions WHERE id=$4
 ON CONFLICT(id) DO UPDATE SET deadline=excluded.deadline,duration=excluded.duration,revision=excluded.revision,cancelled=excluded.cancelled
 WHERE test_assignments.revision<excluded.revision AND test_assignments.plan_id=excluded.plan_id AND test_assignments.task_id=excluded.task_id
 RETURNING id::text`, in.ID, in.Employee, in.Actor, in.Version, in.Deadline, in.Duration, in.Revision, in.Plan, in.Task, in.Cancelled).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if in.Cancelled {
			return nil
		}
		var obj map[string]any
		if err = json.Unmarshal(event.Payload, &obj); err != nil {
			return err
		}
		obj["reason"] = "version_unavailable"
		return enqueue(ctx, tx, r, "talent.test_assignment_rejected.v1", in.ID, in.Revision, obj)
	}
	if err != nil || in.Cancelled {
		return err
	}
	if err = enqueue(ctx, tx, r, "talent.test_assignment_created.v1", in.ID, in.Revision, in); err != nil {
		return err
	}
	// A deadline update can cross a result already committed by Talent.
	var attempt testAttempt
	err = tx.QueryRow(ctx, `SELECT id::text,score,finalized_at FROM test_attempts
 WHERE assignment_id=$1 AND finalized_at IS NOT NULL
 `, in.ID).Scan(&attempt.ID, &attempt.Score, &attempt.Finalized)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return enqueueTestResult(r, tx, in, attempt)
}
