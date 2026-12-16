package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

type basisProfile struct {
	ID      string `json:"profile_id"`
	Version int    `json:"version"`
	Gap     []struct {
		Competency string `json:"competency_id"`
	} `json:"gap"`
}

func profileFor(p *plan, competency string) (*basisProfile, error) {
	if len(p.Basis) == 0 {
		return nil, nil
	}
	var basis struct{ Current, Target *basisProfile }
	if err := json.Unmarshal(p.Basis, &basis); err != nil {
		return nil, err
	}
	for _, profile := range []*basisProfile{basis.Current, basis.Target} {
		if profile == nil {
			continue
		}
		for _, gap := range profile.Gap {
			if gap.Competency == competency {
				return profile, nil
			}
		}
	}
	return nil, nil
}

func (a *app) checkpoints(r *http.Request, tx pgx.Tx, p *plan, actor string) error {
	ctx := r.Context()
	tasks := tasksOf(&p.Content)
	if p.Status == "active" {
		var now time.Time
		if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&now); err != nil {
			return err
		}
		for _, task := range tasks {
			if task.Criterion == "lms_result" && task.EligibleFrom == nil {
				task.EligibleFrom = &now
			}
		}
	}
	for i := range p.Content.Stages {
		for j := range p.Content.Stages[i].Checkpoints {
			point := &p.Content.Stages[i].Checkpoints[j]
			ready := p.Status == "active"
			evidence := map[string]string{}
			for _, id := range point.TaskIDs {
				task := tasks[id]
				if task == nil {
					return errInput
				}
				ready = ready && task.Status == "completed"
				if task.ResultID != "" {
					evidence[id] = task.ResultID
				}
			}
			if ready && !point.Reached {
				var reached time.Time
				err := tx.QueryRow(ctx, `INSERT INTO reached_checkpoints(plan_id,checkpoint_id) VALUES($1,$2)
 ON CONFLICT DO NOTHING RETURNING reached_at`, p.ID, point.ID).Scan(&reached)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				point.Reached = true
				if err == nil {
					manager, err := a.checkpointManager(r, p.Employee)
					if err != nil {
						return err
					}
					if err = enqueue(ctx, tx, r, "development.checkpoint_reached.v1", point.ID, 1, map[string]any{
						"plan_id": p.ID, "checkpoint_id": point.ID, "employee_id": p.Employee, "manager_id": manager, "reached_at": reached,
					}); err != nil {
						return err
					}
				}
			}
			for k := range point.Rules {
				rule := &point.Rules[k]
				profile, err := profileFor(p, rule.Competency)
				if err != nil {
					return err
				}
				if profile == nil {
					return errInput
				}
				if rule.Actor == "" {
					rule.Actor = actor
				}
				if !ready || !point.Reached || rule.Outcome != "" {
					continue
				}
				var testResult *string
				if rule.TestTask != "" {
					task := tasks[rule.TestTask]
					if task == nil || task.ResultScore == nil || *task.ResultScore < *rule.MinimumScore ||
						task.Status != "completed" {
						continue
					}
					testResult = &task.ResultID
				}
				var execution string
				err = tx.QueryRow(ctx, `INSERT INTO fired_competency_rules(plan_id,rule_id) VALUES($1,$2)
 ON CONFLICT DO NOTHING RETURNING id::text`, p.ID, rule.ID).Scan(&execution)
				if errors.Is(err, pgx.ErrNoRows) {
					continue
				}
				if err != nil {
					return err
				}
				rule.Outcome = "processing"
				if err = enqueue(ctx, tx, r, "development.competency_rule_triggered.v1", execution, 1, map[string]any{
					"rule_execution_id": execution, "rule_id": rule.ID, "rule_revision": 1, "plan_id": p.ID, "checkpoint_id": point.ID,
					"employee_id": p.Employee, "competency_id": rule.Competency, "level": rule.Level, "mode": rule.Mode,
					"configured_by": rule.Actor, "profile_id": profile.ID, "profile_version": profile.Version, "evidence": evidence, "test_result_id": testResult,
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (a *app) applyRuleOutcome(ctx context.Context, tx pgx.Tx, event envelope) error {
	var result struct {
		Execution string `json:"rule_execution_id"`
		Plan      string `json:"plan_id"`
		Mode      string `json:"mode"`
		Method    string `json:"method"`
		Employee  string `json:"employee_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(event.Payload, &result); err != nil {
		return errInput
	}
	if !uuid(result.Execution) || !uuid(result.Plan) || !uuid(result.Employee) {
		return errInput
	}
	var status string
	switch event.Type {
	case "talent.competency_rule_rejected.v1":
		if result.Execution != event.Aggregate || !contains([]string{"scope_changed", "invalid_level_or_profile", "newer_assessment"}, result.Reason) {
			return errInput
		}
		status = result.Reason
	case "talent.competency_level_changed.v2", "talent.competency_level_pending.v2":
		if result.Employee != event.Aggregate || result.Method != "plan_rule" {
			return errInput
		}
		status = "final"
		if event.Type == "talent.competency_level_pending.v2" {
			status = "pending"
		}
		if result.Mode != status {
			return errInput
		}
	default:
		return errInput
	}
	p, err := loadPlan(ctx, tx, result.Plan, true)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Employee != result.Employee {
		return errInput
	}
	var ruleID string
	err = tx.QueryRow(ctx, "UPDATE fired_competency_rules SET outcome=$3 WHERE id=$1 AND plan_id=$2 AND outcome IS NULL RETURNING rule_id::text",
		result.Execution, p.ID, status).Scan(&ruleID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	for i := range p.Content.Stages {
		for j := range p.Content.Stages[i].Checkpoints {
			point := &p.Content.Stages[i].Checkpoints[j]
			for k := range point.Rules {
				if point.Rules[k].ID == ruleID {
					point.Rules[k].Outcome = status
					return a.recordExternal(ctx, tx, event, &p, nil, "competency_rule")
				}
			}
		}
	}
	return nil
}

func (a *app) checkpointManager(r *http.Request, employee string) (*string, error) {
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://employee:8080/internal/v1/development/manager/"+employee, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	request.Header.Set("X-Service-Token", os.Getenv("DEVELOPMENT_EMPLOYEE_TOKEN"))
	response, err := a.employee.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		return nil, errors.New("Employee checkpoint recipients unavailable")
	}
	var manager struct {
		ID *string `json:"manager_id"`
	}
	if err = json.NewDecoder(response.Body).Decode(&manager); err != nil {
		return nil, err
	}
	if manager.ID != nil && !uuid(*manager.ID) {
		return nil, errInput
	}
	return manager.ID, nil
}
