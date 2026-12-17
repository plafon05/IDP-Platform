package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

func (a *app) reserveRoster(w http.ResponseWriter, r *http.Request) {
	if !talentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	actor, err := a.assertedActor(r, "talent")
	if err != nil {
		if errors.Is(err, errActorAssertion) || errors.Is(err, pgx.ErrNoRows) {
			fail(w, r, 401, "UNAUTHORIZED")
		} else {
			fail(w, r, 503, "UNAVAILABLE")
		}
		return
	}
	hr, manager := has(actor, "hr_admin"), has(actor, "manager")
	if !hr && !manager {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" && !uuidField(after) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var data json.RawMessage
	err = a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object(
 'id',id,'name',full_name,'can_decide',can_decide,'can_recommend',can_recommend,'active',active) ORDER BY id),'[]')
 FROM (SELECT id,full_name,(active AND hris_employed) AS active,
 $2 AND ($3::uuid IS NULL OR department_id=$3) AS can_decide,
 $4 AND active AND hris_employed AND manager_id=$5 AND id<>$5 AS can_recommend
 FROM employees WHERE (NULLIF($1,'') IS NULL OR id>NULLIF($1,'')::uuid)
 AND (($2 AND ($3::uuid IS NULL OR department_id=$3)) OR ($4 AND active AND hris_employed AND manager_id=$5 AND id<>$5))
 ORDER BY id LIMIT 50) roster`, after, hr, actor.HRDepartment, manager, actor.EmployeeID).Scan(&data)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, data)
}
