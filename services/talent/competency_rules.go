package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *app) applyCompetencyRule(ctx context.Context, tx pgx.Tx, event envelope) error {
	var rule struct {
		ProfileID      string            `json:"profile_id"`
		ProfileVersion int               `json:"profile_version"`
		ID             string            `json:"rule_execution_id"`
		Rule           string            `json:"rule_id"`
		Revision       int64             `json:"rule_revision"`
		Plan           string            `json:"plan_id"`
		Checkpoint     string            `json:"checkpoint_id"`
		Employee       string            `json:"employee_id"`
		Competency     string            `json:"competency_id"`
		Level          int               `json:"level"`
		Mode           string            `json:"mode"`
		Actor          string            `json:"configured_by"`
		Evidence       map[string]string `json:"evidence"`
		TestResult     *string           `json:"test_result_id"`
	}
	if json.Unmarshal(event.Payload, &rule) != nil || rule.ID != event.Aggregate || rule.Revision != event.Version ||
		!uuid(rule.Rule) || !uuid(rule.Plan) || !uuid(rule.Checkpoint) || !uuid(rule.Employee) || !uuid(rule.Competency) ||
		!uuid(rule.Actor) || !uuid(rule.ProfileID) || rule.ProfileVersion < 1 || !optionalUUID(rule.TestResult) ||
		rule.Mode != "pending" && rule.Mode != "final" {
		return errInput
	}
	for task, result := range rule.Evidence {
		if !uuid(task) || !uuid(result) {
			return errInput
		}
	}
	tag, err := tx.Exec(ctx, `INSERT INTO competency_rule_executions(id,plan_id,rule_id,rule_revision,employee_id,occurred_at,evidence,outcome)
 VALUES($1,$2,$3,$4,$5,$6,$7,'processing') ON CONFLICT DO NOTHING`,
		rule.ID, rule.Plan, rule.Rule, rule.Revision, rule.Employee, event.OccurredAt, event.Payload)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	var projectionRevision int64
	err = tx.QueryRow(ctx, "SELECT revision FROM employee_projection WHERE employee_id=$1 FOR UPDATE", rule.Employee).Scan(&projectionRevision)
	reason := ""
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return errProjection
	case err != nil:
		return err
	}
	resp, err := a.employeeRequest(ctx, http.MethodGet, "/internal/v1/talent/manager-scope/"+rule.Employee+"/"+rule.Actor, nil, "", "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusForbidden:
		reason = "scope_changed"
	case http.StatusOK:
		var scope struct {
			Revision int64 `json:"revision"`
		}
		if err = json.NewDecoder(resp.Body).Decode(&scope); err != nil {
			return err
		}
		if scope.Revision != projectionRevision {
			return errProjection
		}
	default:
		return errors.New("Employee manager scope unavailable")
	}
	if reason == "" {
		var valid, newer bool
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM profile_requirements WHERE profile_id=$1 AND version=$2 AND competency_id=$3)
 AND EXISTS(SELECT 1 FROM competency_scale_levels WHERE competency_id=$3 AND level=$4),
 EXISTS(SELECT 1 FROM assessments WHERE employee_id=$5 AND competency_id=$3 AND mode<>'self' AND created_at>=$6)`,
			rule.ProfileID, rule.ProfileVersion, rule.Competency, rule.Level, rule.Employee, event.OccurredAt).Scan(&valid, &newer)
		if err != nil {
			return err
		}
		if !valid {
			reason = "invalid_level_or_profile"
		}
		if newer {
			reason = "newer_assessment"
		}
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-Request-ID", event.CorrelationID)
	if reason != "" {
		_, err = tx.Exec(ctx, "UPDATE competency_rule_executions SET outcome=$2 WHERE id=$1", rule.ID, reason)
		if err != nil {
			return err
		}
		return enqueue(ctx, tx, r, "talent.competency_rule_rejected.v1", rule.ID, rule.Revision, map[string]any{
			"rule_execution_id": rule.ID, "plan_id": rule.Plan, "employee_id": rule.Employee, "reason": reason,
		})
	}
	var id int64
	var created time.Time
	err = tx.QueryRow(ctx, `INSERT INTO assessments(request_id,employee_id,competency_id,level,mode,author_id,basis,profile_id,profile_version)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id,created_at`, rule.ID, rule.Employee, rule.Competency, rule.Level,
		rule.Mode, rule.Actor, "Правило ИПР "+rule.Rule+" · контрольная точка "+rule.Checkpoint, rule.ProfileID, rule.ProfileVersion).Scan(&id, &created)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE competency_rule_executions SET outcome=$2,assessment_id=$3 WHERE id=$1", rule.ID, rule.Mode, id)
	if err != nil {
		return err
	}
	kind := "talent.competency_level_pending.v2"
	if rule.Mode == "final" {
		kind = "talent.competency_level_changed.v2"
	}
	return enqueue(ctx, tx, r, kind, rule.Employee, id, map[string]any{
		"employee_id": rule.Employee, "author_id": rule.Actor, "competency_id": rule.Competency, "level": rule.Level,
		"mode": rule.Mode, "record_id": strconv.FormatInt(id, 10), "profile_id": rule.ProfileID, "profile_version": rule.ProfileVersion,
		"resolves_id": nil, "method": "plan_rule", "assessed_at": created, "rule_execution_id": rule.ID, "plan_id": rule.Plan,
	})
}
