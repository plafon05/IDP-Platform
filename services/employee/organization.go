package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

func ensurePosition(ctx context.Context, tx pgx.Tx, name string, qualification *string) (*string, error) {
	if strings.TrimSpace(name) == "" {
		return nil, nil
	}
	var id string
	err := tx.QueryRow(ctx, `INSERT INTO positions(name,qualification) VALUES($1,$2)
 ON CONFLICT(name,(COALESCE(qualification,''))) DO UPDATE SET name=excluded.name RETURNING id::text`, name, qualification).Scan(&id)
	return &id, err
}

func (a *app) positions(w http.ResponseWriter, r *http.Request, actor identity) {
	if !has(actor, "hr_admin") {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var result json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY name,qualification,id),'[]') FROM positions p`).Scan(&result)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, result)
}

func (a *app) savePosition(w http.ResponseWriter, r *http.Request, actor identity) {
	if !has(actor, "hr_admin") || actor.HRDepartment != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var in struct {
		Name          string  `json:"name"`
		Qualification *string `json:"qualification"`
		Revision      int64   `json:"revision"`
	}
	if !decode(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	in.Name = strings.TrimSpace(in.Name)
	if in.Qualification != nil {
		value := strings.TrimSpace(*in.Qualification)
		in.Qualification = nil
		if value != "" {
			in.Qualification = &value
		}
	}
	if in.Name == "" || len([]rune(in.Name)) > 200 || strings.ContainsRune(in.Name, 0) ||
		in.Qualification != nil && (len([]rune(*in.Qualification)) > 255 || strings.ContainsRune(*in.Qualification, 0)) ||
		id != "" && (!uuidField(id) || in.Revision < 1) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(ctx)
	scope, err := lockHR(ctx, tx, actor)
	if err != nil || scope != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var revision int64
	if id == "" {
		err = tx.QueryRow(ctx, `INSERT INTO positions(name,qualification) VALUES($1,$2) RETURNING id::text,revision`,
			in.Name, in.Qualification).Scan(&id, &revision)
	} else {
		err = tx.QueryRow(ctx, `UPDATE positions SET name=$2,qualification=$3,revision=revision+1
 WHERE id=$1 AND revision=$4 RETURNING revision`, id, in.Name, in.Qualification, in.Revision).Scan(&revision)
		if err == nil {
			// Refresh the compatibility display label and publish a new personnel snapshot for each affected employee.
			_, err = tx.Exec(ctx, `WITH changed AS (
 UPDATE employees SET position=$2,revision=revision+1 WHERE position_id=$1 RETURNING *
 ), history AS (
 INSERT INTO employee_history(employee_id,actor_id,revision,change)
 SELECT id,$3,revision,jsonb_build_object('position_id',position_id,'position',position,'qualification',$5::text) FROM changed
 )
 INSERT INTO outbox(event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload,topic,correlation_id)
 SELECT gen_random_uuid(),'employee.updated.v1',id,revision,1,now(),
 jsonb_build_object('employee_id',id,'hire_id',hire_id,'department_id',department_id,'manager_id',manager_id,
 'position',position,'position_id',position_id,'position_profile_id',position_profile_id,'active',active AND hris_employed,
 'employed',hris_employed,'auth_revision',revision),'employee.events.v1',$4
 FROM changed`, id, in.Name, actor.AccountID, r.Header.Get("X-Request-ID"), in.Qualification)
		}
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		fail(w, r, 409, "CONFLICT")
		return
	}
	writeJSON(w, 200, map[string]any{"id": id, "revision": revision})
}

var errDepartmentCycle = errors.New("department cycle")

func changeDepartment(ctx context.Context, tx pgx.Tx, id, name string, parent *string, revision int64) (string, int64, error) {
	if id == "" {
		err := tx.QueryRow(ctx, `INSERT INTO departments(name,parent_id) VALUES($1,$2)
 RETURNING id::text,revision`, name, parent).Scan(&id, &revision)
		return id, revision, err
	}
	if parent != nil {
		var cycle bool
		err := tx.QueryRow(ctx, `WITH RECURSIVE ancestors AS (
 SELECT id,parent_id FROM departments WHERE id=$1
 UNION SELECT d.id,d.parent_id FROM departments d JOIN ancestors a ON d.id=a.parent_id
 ) SELECT EXISTS(SELECT 1 FROM ancestors WHERE id=$2)`, *parent, id).Scan(&cycle)
		if err != nil {
			return id, 0, err
		}
		if cycle {
			return id, 0, errDepartmentCycle
		}
	}
	err := tx.QueryRow(ctx, `UPDATE departments SET name=$2,parent_id=$3,revision=revision+1
 WHERE id=$1 AND revision=$4 RETURNING revision`, id, name, parent, revision).Scan(&revision)
	return id, revision, err
}
