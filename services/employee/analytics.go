package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

func analyticsService(r *http.Request) bool {
	key := os.Getenv("ANALYTICS_EMPLOYEE_TOKEN")
	return key != "" && subtle.ConstantTimeCompare([]byte(key), []byte(r.Header.Get("X-Service-Token"))) == 1
}

func (a *app) analyticsScope(w http.ResponseWriter, r *http.Request) {
	if !analyticsService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	account := r.URL.Query().Get("account")
	if account == "" {
		actor, err := a.assertedActor(r.WithContext(ctx), "analytics")
		if err != nil {
			status, code := 503, "UNAVAILABLE"
			if errors.Is(err, errActorAssertion) || errors.Is(err, pgx.ErrNoRows) {
				status, code = 401, "UNAUTHORIZED"
			}
			fail(w, r, status, code)
			return
		}
		account = actor.AccountID
	}
	if !uuidField(account) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var data json.RawMessage
	err := a.db.QueryRow(ctx, `WITH actor AS (
 SELECT e.id,r.role,r.department_id
 FROM accounts a JOIN employees e ON e.id=a.employee_id
 JOIN role_assignments r ON r.account_id=a.id
 WHERE a.id=$1 AND e.active AND e.hris_employed AND r.role IN ('manager','hr_admin')
 ) SELECT jsonb_build_object('account_id',$1::uuid,'employees',coalesce((
 SELECT jsonb_agg(jsonb_build_object('id',item.id,'name',item.full_name,'department_id',item.department_id,
 'department',item.department,'position_id',item.position_id,'position',item.position) ORDER BY item.id)
 FROM (SELECT e.id,e.full_name,e.department_id,d.name AS department,e.position_id,e.position FROM employees e
 LEFT JOIN departments d ON d.id=e.department_id
 WHERE EXISTS (SELECT 1 FROM actor WHERE (role='hr_admin' AND (actor.department_id IS NULL OR actor.department_id=e.department_id))
 OR (role='manager' AND e.manager_id=actor.id AND e.id<>actor.id))) item
 ),'[]'::jsonb)) FROM (SELECT 1 WHERE EXISTS(SELECT 1 FROM actor)) authorised`, account).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 403, "FORBIDDEN")
	} else if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
	} else {
		writeJSON(w, 200, data)
	}
}

func (a *app) analyticsEvents(w http.ResponseWriter, r *http.Request) {
	if !analyticsService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" && !uuidField(after) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var payload json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(to_jsonb(e) ORDER BY event_id),'[]') FROM (
 SELECT event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload
 FROM outbox WHERE topic='employee.events.v1' AND event_type IN
 ('employee.hired.v1','employee.updated.v1','employee.deactivated.v1','employee.organization_changed.v1')
 AND (NULLIF($1,'') IS NULL OR event_id>NULLIF($1,'')::uuid) ORDER BY event_id LIMIT 100) e`, after).Scan(&payload)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, payload)
}
