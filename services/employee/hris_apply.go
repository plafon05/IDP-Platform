package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type review struct {
	Status string
	Detail map[string]any
}

func conflict(code string) review { return review{"conflict", map[string]any{"code": code}} }
func applied() review             { return review{"applied", map[string]any{}} }
func outdated() review            { return review{"obsolete", map[string]any{}} }

type ChangeDispatchStrategy interface {
	Dispatch(context.Context, pgx.Tx, string, hrisRecord, applyOptions) (review, error)
}
type EmployeeDispatchStrategy struct{ app *app }
type OrganizationDispatchStrategy struct{}
type applyOptions struct {
	create    bool
	actor     *string
	operation string
}

func (h *HRISImportService) dispatch(ctx context.Context, tx pgx.Tx, r hrisRecord, options applyOptions) (review, error) {
	var strategy ChangeDispatchStrategy = EmployeeDispatchStrategy{h.app}
	if r.Target == "ORGANIZATION" {
		strategy = OrganizationDispatchStrategy{}
	}
	outcome, err := strategy.Dispatch(ctx, tx, h.source, r, options)
	if r.Target == "ORGANIZATION" && options.create && outcome.Status == "conflict" {
		outcome.Detail["create_requested"] = true
	}
	return outcome, err
}

func (h *HRISImportService) ApplyDataUseCase(ctx context.Context, conn *pgxpool.Conn, page hrisPage, cursor, operation string) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(820115)"); err != nil {
		return err
	}
	organizations := false
	for _, r := range page.Records {
		organizations = organizations || r.Target == "ORGANIZATION"
		payload, err := json.Marshal(r)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO hris_records(source,record_id,target,external_id,version,payload,status)
  VALUES($1,$2,$3,$4,$5,$6,'received') ON CONFLICT DO NOTHING`, h.source, r.RecordID, r.Target, r.ExternalID, r.Version, payload)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var same bool
			if err = tx.QueryRow(ctx, "SELECT payload=$3::jsonb FROM hris_records WHERE source=$1 AND record_id=$2", h.source, r.RecordID, payload).Scan(&same); err != nil {
				return err
			}
			if !same {
				return hrisError("HRIS_RECORD_ID_REUSED")
			}
			continue
		}
		var sameVersion bool
		err = tx.QueryRow(ctx, `SELECT payload - 'record_id' = $6::jsonb - 'record_id'
        FROM hris_records WHERE source=$1 AND target=$2 AND external_id=$3 AND version=$4 AND record_id<>$5 LIMIT 1`,
			h.source, r.Target, r.ExternalID, r.Version, r.RecordID, payload).Scan(&sameVersion)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil {
			if !sameVersion {
				return hrisError("HRIS_VERSION_REUSED")
			}
			if err = h.saveReview(ctx, tx, r, outdated(), nil); err != nil {
				return err
			}
			continue
		}
		outcome, err := h.dispatch(ctx, tx, r, applyOptions{operation: operation})
		if err != nil {
			return err
		}
		if err = h.saveReview(ctx, tx, r, outcome, nil); err != nil {
			return err
		}
	}
	if organizations || page.More != nil && !*page.More {
		if err = h.retryDepartments(ctx, tx, operation); err != nil {
			return err
		}
	}
	next := page.Next
	if next == "" {
		next = cursor
	}
	if _, err = tx.Exec(ctx, "UPDATE sync_state SET checkpoint=$2 WHERE source=$1", h.source, next); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (h *HRISImportService) saveReview(ctx context.Context, tx pgx.Tx, r hrisRecord, outcome review, actor *string) error {
	detail, err := json.Marshal(outcome.Detail)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE hris_records SET status=$3,detail=$4,resolved_by=COALESCE($5,resolved_by)
 WHERE source=$1 AND record_id=$2`, h.source, r.RecordID, outcome.Status, detail, actor); err != nil {
		return err
	}
	if outcome.Status != "applied" && outcome.Status != "difference" && !(r.Target == "ORGANIZATION" && outcome.Status == "conflict") {
		return nil
	}
	_, err = tx.Exec(ctx, `UPDATE hris_records SET status='obsolete' WHERE source=$1 AND target=$2 AND external_id=$3
 AND version<$4 AND status IN ('conflict','difference')`, h.source, r.Target, r.ExternalID, r.Version)
	return err
}

func owners(ctx context.Context, tx pgx.Tx, source string) (map[string]bool, error) {
	rows, err := tx.Query(ctx, "SELECT field_group, owner='HRIS' FROM field_source_policies WHERE source=$1", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]bool{}
	for rows.Next() {
		var field string
		var hris bool
		if err := rows.Scan(&field, &hris); err != nil {
			return nil, err
		}
		result[field] = hris
	}
	return result, rows.Err()
}

// Retry recorded organizational dependencies after a page or an explicit mapping change.
func (h *HRISImportService) retryDepartments(ctx context.Context, tx pgx.Tx, operation string) error {
	for {
		rows, err := tx.Query(ctx, `SELECT r.payload,COALESCE(r.detail->>'create_requested'='true',false)
 FROM hris_records r
 LEFT JOIN external_department_mappings own ON own.source=r.source AND own.external_id=r.external_id
 LEFT JOIN external_department_mappings parent ON parent.source=r.source
  AND parent.external_id=r.payload->>'parent_department_id'
 WHERE r.source=$1 AND r.target='ORGANIZATION' AND r.status='conflict'
  AND r.payload ? 'parent_department_id'
  AND (own.department_id IS NOT NULL OR r.detail->>'create_requested'='true')
  AND (r.payload->>'parent_department_id' IS NULL OR parent.department_id IS NOT NULL
   OR r.detail->>'code'='DEPARTMENT_MAPPING_REQUIRED')
 ORDER BY r.version DESC,r.external_id,r.record_id`, h.source)
		if err != nil {
			return err
		}
		type pendingDepartment struct {
			Payload []byte
			Create  bool
		}
		pending, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pendingDepartment])
		if err != nil {
			return err
		}
		progress := false
		for _, item := range pending {
			var record hrisRecord
			if err = json.Unmarshal(item.Payload, &record); err != nil {
				return err
			}
			outcome, err := h.dispatch(ctx, tx, record, applyOptions{create: item.Create, operation: operation})
			if err != nil {
				return err
			}
			if err = h.saveReview(ctx, tx, record, outcome, nil); err != nil {
				return err
			}
			progress = progress || outcome.Status != "conflict"
		}
		if !progress {
			return nil
		}
	}
}

func (OrganizationDispatchStrategy) Dispatch(ctx context.Context, tx pgx.Tx, source string, r hrisRecord, options applyOptions) (review, error) {
	var newer bool
	err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM hris_records
 WHERE source=$1 AND target='ORGANIZATION' AND external_id=$2 AND version>$3)`,
		source, r.ExternalID, r.Version).Scan(&newer)
	if err != nil {
		return review{}, err
	}
	if newer {
		return outdated(), nil
	}

	var id, name string
	var parent *string
	var version, currentRevision int64
	err = tx.QueryRow(ctx, `SELECT m.department_id::text,m.last_version,d.name,d.parent_id::text,d.revision FROM external_department_mappings m
 JOIN departments d ON d.id=m.department_id WHERE m.source=$1 AND m.external_id=$2`,
		source, r.ExternalID).Scan(&id, &version, &name, &parent, &currentRevision)
	creating := errors.Is(err, pgx.ErrNoRows)
	switch {
	case creating:
		if !options.create {
			return conflict("DEPARTMENT_MAPPING_REQUIRED"), nil
		}
	case err != nil:
		return review{}, err
	case version >= r.Version && (version > r.Version || options.actor == nil):
		return outdated(), nil
	}
	externalParent, valid := r.parentDepartment()
	if !valid {
		return review{}, hrisError("HRIS_INVALID_RECORD")
	}
	var incomingParent *string
	if externalParent != nil {
		if *externalParent == r.ExternalID {
			return conflict("DEPARTMENT_CYCLE"), nil
		}
		err = tx.QueryRow(ctx, "SELECT department_id::text FROM external_department_mappings WHERE source=$1 AND external_id=$2",
			source, *externalParent).Scan(&incomingParent)
		if errors.Is(err, pgx.ErrNoRows) {
			outcome := conflict("DEPARTMENT_PARENT_MAPPING_REQUIRED")
			outcome.Detail["external_parent_id"] = *externalParent
			return outcome, nil
		}
		if err != nil {
			return review{}, err
		}
	}
	result := applied()
	nextName, nextParent := r.Name, incomingParent
	if !creating {
		policy, err := owners(ctx, tx, source)
		if err != nil {
			return review{}, err
		}
		nextName = reconcile(&result, "name", name, r.Name, policy["organization"])
		nextParent = parent
		if len(r.ParentDepartment) > 0 {
			nextParent = reconcile(&result, "parent_id", parent, incomingParent, policy["organization"])
		}
	}
	if creating || nextName != name || !reflect.DeepEqual(parent, nextParent) {
		var revision int64
		id, revision, err = changeDepartment(ctx, tx, id, nextName, nextParent, currentRevision)
		if errors.Is(err, errDepartmentCycle) {
			return conflict("DEPARTMENT_CYCLE"), nil
		}
		if err != nil {
			return review{}, err
		}
		if creating {
			if _, err = tx.Exec(ctx, "INSERT INTO external_department_mappings(source,external_id,department_id) VALUES($1,$2,$3)",
				source, r.ExternalID, id); err != nil {
				return review{}, err
			}
		}
		payload := map[string]any{"department_id": id, "name": nextName, "revision": revision, "parent_id": nextParent}
		if err = personnelEvent(ctx, tx, "employee.organization_changed.v1", id, revision, payload, options.operation); err != nil {
			return review{}, err
		}
	}
	_, err = tx.Exec(ctx, "UPDATE external_department_mappings SET last_version=$3 WHERE source=$1 AND external_id=$2", source, r.ExternalID, r.Version)
	return result, err
}

type personnel struct {
	Name       string  `json:"full_name"`
	Department *string `json:"department_id"`
	Manager    *string `json:"manager_id"`
	Position   string  `json:"position"`
	PositionID *string `json:"position_id"`
	Profile    *string `json:"position_profile_id"`
	Employed   bool    `json:"hris_employed"`
}

func chooseOwner(hris bool) string {
	if hris {
		return "HRIS"
	}
	return "LOCAL"
}

func reconcile[T any](result *review, field string, local T, incoming T, hris bool) T {
	if reflect.DeepEqual(local, incoming) {
		return local
	}
	result.Detail[field] = map[string]any{"local": local, "external": incoming, "owner": chooseOwner(hris)}
	if hris {
		return incoming
	}
	result.Status = "difference"
	return local
}

func (s EmployeeDispatchStrategy) Dispatch(ctx context.Context, tx pgx.Tx, source string, r hrisRecord, options applyOptions) (review, error) {
	var id, hireID string
	var hireKey, accountEmail *string
	var version int64
	var active bool
	var current personnel
	err := tx.QueryRow(ctx, `SELECT e.id::text,m.last_version,m.last_hire_key,e.hire_id::text,e.active,e.full_name,
 e.department_id::text,e.manager_id::text,e.position,e.position_id::text,e.position_profile_id::text,e.hris_employed,a.email
 FROM external_employee_mappings m JOIN employees e ON e.id=m.employee_id
 LEFT JOIN accounts a ON a.employee_id=e.id WHERE m.source=$1 AND m.external_id=$2 FOR UPDATE OF e`, source, r.ExternalID).
		Scan(&id, &version, &hireKey, &hireID, &active, &current.Name, &current.Department, &current.Manager, &current.Position, &current.PositionID, &current.Profile, &current.Employed, &accountEmail)
	creating := errors.Is(err, pgx.ErrNoRows) && options.create
	switch {
	case errors.Is(err, pgx.ErrNoRows) && !creating:
		return conflict("EMPLOYEE_MAPPING_REQUIRED"), nil
	case err != nil && !creating:
		return review{}, err
	case version > r.Version || version == r.Version && options.actor == nil:
		return outdated(), nil
	}
	policy, err := owners(ctx, tx, source)
	if err != nil {
		return review{}, err
	}
	if creating && (!*r.Employed || r.Email == "") {
		return conflict("NEW_HIRE_DATA_REQUIRED"), nil
	}
	rehire := hireKey != nil && *hireKey != r.HireKey
	if rehire && (!policy["employment"] || !*r.Employed) {
		return conflict("HIRE_REVIEW_REQUIRED"), nil
	}
	if rehire {
		var known bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM hris_hires WHERE source=$1 AND external_id=$2 AND hire_key=$3)", source, r.ExternalID, r.HireKey).Scan(&known); err != nil {
			return review{}, err
		}
		if known {
			return conflict("HIRE_KEY_REUSED"), nil
		}
	}
	var incoming personnel
	incoming.Name, incoming.Position, incoming.Employed = r.Name, r.Position, *r.Employed
	err = tx.QueryRow(ctx, "SELECT department_id::text FROM external_department_mappings WHERE source=$1 AND external_id=$2", source, r.Department).Scan(&incoming.Department)
	if errors.Is(err, pgx.ErrNoRows) {
		return conflict("DEPARTMENT_MAPPING_REQUIRED"), nil
	}
	if err != nil {
		return review{}, err
	}
	if r.Manager != "" {
		err = tx.QueryRow(ctx, "SELECT employee_id::text FROM external_employee_mappings WHERE source=$1 AND external_id=$2", source, r.Manager).Scan(&incoming.Manager)
		if errors.Is(err, pgx.ErrNoRows) {
			return conflict("MANAGER_MAPPING_REQUIRED"), nil
		}
		if err != nil {
			return review{}, err
		}
	}
	err = tx.QueryRow(ctx, `SELECT m.profile_id::text,p.id::text,p.name FROM position_profile_mappings m JOIN positions p ON p.id=m.position_id
 WHERE m.source=$1 AND m.position_code=$2 AND m.qualification_code=$3`, source, r.Position, r.Qualification).Scan(&incoming.Profile, &incoming.PositionID, &incoming.Position)
	if errors.Is(err, pgx.ErrNoRows) {
		return conflict("POSITION_PROFILE_REQUIRED"), nil
	}
	if err != nil {
		return review{}, err
	}

	result := applied()
	next := incoming
	if !creating {
		next.Name = reconcile(&result, "full_name", current.Name, incoming.Name, policy["name"])
		next.Department = reconcile(&result, "department_id", current.Department, incoming.Department, policy["organization"])
		next.Manager = reconcile(&result, "manager_id", current.Manager, incoming.Manager, policy["organization"])
		next.Position = reconcile(&result, "position", current.Position, incoming.Position, policy["position"])
		next.PositionID = reconcile(&result, "position_id", current.PositionID, incoming.PositionID, policy["position"])
		next.Profile = reconcile(&result, "position_profile_id", current.Profile, incoming.Profile, policy["position"])
		next.Employed = reconcile(&result, "employment", current.Employed, incoming.Employed, policy["employment"])
		if r.Email != "" && (accountEmail == nil || *accountEmail != lowerEmail(r.Email)) {
			reconcile(&result, "email", accountEmail, &r.Email, false)
		}
	}
	if rehire && (next.Profile == nil || next.Department == nil) {
		return conflict("HIRE_PROFILE_REQUIRED"), nil
	}
	if next.Manager != nil && !creating && !reflect.DeepEqual(next.Manager, current.Manager) {
		var cycle bool
		if err = tx.QueryRow(ctx, `WITH RECURSIVE ancestors AS (SELECT id,manager_id FROM employees WHERE id=$1 UNION
  SELECT e.id,e.manager_id FROM employees e JOIN ancestors a ON e.id=a.manager_id)
  SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=$2)`, *next.Manager, id).Scan(&cycle); err != nil {
			return review{}, err
		}
		if cycle {
			return conflict("MANAGER_CYCLE"), nil
		}
	}
	var revision int64
	switch {
	case creating:
		var exists bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM accounts WHERE email=$1)", lowerEmail(r.Email)).Scan(&exists); err != nil {
			return review{}, err
		}
		if exists {
			return conflict("EMAIL_ALREADY_USED"), nil
		}
		err = tx.QueryRow(ctx, `INSERT INTO employees(full_name,department_id,manager_id,position,position_profile_id,position_id)
  VALUES($1,$2,$3,$4,$5,$6) RETURNING id::text,hire_id::text,revision`, next.Name, next.Department, next.Manager, next.Position, next.Profile, next.PositionID).Scan(&id, &hireID, &revision)
		if err != nil {
			return review{}, err
		}
		active = true
		var account string
		if err = tx.QueryRow(ctx, "INSERT INTO accounts(employee_id,email) VALUES($1,$2) RETURNING id::text", id, lowerEmail(r.Email)).Scan(&account); err != nil {
			return review{}, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO role_assignments(account_id,role) VALUES($1,'employee')", account); err != nil {
			return review{}, err
		}
		if !s.app.oidc() {
			if err = s.app.challenge(ctx, tx, account, lowerEmail(r.Email), "activate", options.operation); err != nil {
				return review{}, err
			}
		}
		if _, err = tx.Exec(ctx, "INSERT INTO external_employee_mappings(source,external_id,employee_id) VALUES($1,$2,$3)", source, r.ExternalID, id); err != nil {
			return review{}, err
		}
	case rehire || !reflect.DeepEqual(next, current):
		err = tx.QueryRow(ctx, `UPDATE employees SET full_name=$2,department_id=$3,manager_id=$4,position=$5,position_profile_id=$6,position_id=$9,
  hris_employed=$7,hire_id=CASE WHEN $8 THEN gen_random_uuid() ELSE hire_id END,revision=revision+1
  WHERE id=$1 RETURNING hire_id::text,revision`, id, next.Name, next.Department, next.Manager, next.Position, next.Profile, next.Employed, rehire, next.PositionID).Scan(&hireID, &revision)
		if err != nil {
			return review{}, err
		}
		if !next.Employed || rehire {
			if _, err = tx.Exec(ctx, "UPDATE sessions SET revoked=true WHERE account_id=(SELECT id FROM accounts WHERE employee_id=$1)", id); err != nil {
				return review{}, err
			}
		}
	}
	if hireKey == nil || rehire {
		if _, err = tx.Exec(ctx, "INSERT INTO hris_hires(source,external_id,hire_key,hire_id) VALUES($1,$2,$3,$4)", source, r.ExternalID, r.HireKey, hireID); err != nil {
			return review{}, err
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE external_employee_mappings SET last_version=$3,last_hire_key=$4 WHERE source=$1 AND external_id=$2", source, r.ExternalID, r.Version, r.HireKey); err != nil {
		return review{}, err
	}
	if revision > 0 {
		history, err := json.Marshal(map[string]any{"source": source, "record_id": r.RecordID, "before": current, "after": next})
		if err != nil {
			return review{}, err
		}
		if _, err = tx.Exec(ctx, "INSERT INTO employee_history(employee_id,actor_id,revision,change) VALUES($1,$2,$3,$4)", id, options.actor, revision, history); err != nil {
			return review{}, err
		}
		event := "employee.updated.v1"
		if creating || rehire {
			event = "employee.hired.v1"
		}
		if !next.Employed && current.Employed {
			event = "employee.deactivated.v1"
		}
		payload := map[string]any{"employee_id": id, "hire_id": hireID, "department_id": next.Department, "manager_id": next.Manager,
			"position": next.Position, "position_id": next.PositionID, "position_profile_id": next.Profile, "active": active && next.Employed,
			"employed": next.Employed, "auth_revision": revision}
		err = personnelEvent(ctx, tx, event, id, revision, payload, options.operation)

		if err != nil {
			return review{}, err
		}
	}
	return result, nil
}

func lowerEmail(email string) string { return strings.ToLower(email) }

func personnelEvent(ctx context.Context, tx pgx.Tx, event, id string, revision int64, payload map[string]any, operation string) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,topic,correlation_id)
         VALUES(gen_random_uuid(),$1,$2,$3,1,now(),$4,'employee.events.v1',$5)`, event, id, revision, body, operation)
	return err
}
