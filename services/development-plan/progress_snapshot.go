package main

import (
	"encoding/json"
	"net/http"
)

func (a *app) progressSnapshot(w http.ResponseWriter, r *http.Request) {
	if !serviceToken(r, "TALENT_DEVELOPMENT_TOKEN") {
		problem(w, r, errAuth)
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" && !uuid(after) {
		problem(w, r, errInput)
		return
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(jsonb_build_object(
 'plan_id',p.plan_id,'employee_id',p.snapshot->>'employee_id','status',p.snapshot->>'status',
 'adaptation',p.snapshot->>'hire_id' IS NOT NULL,'progress',p.snapshot->'progress','revision',p.revision,
 'occurred_at',p.occurred_at) ORDER BY p.plan_id),'[]')
 FROM (SELECT p.id FROM plans p WHERE NULLIF($1,'') IS NULL OR p.id>NULLIF($1,'')::uuid ORDER BY id LIMIT 100) batch
 JOIN LATERAL(SELECT * FROM plan_revisions WHERE plan_id=batch.id ORDER BY revision DESC LIMIT 1)p ON true`, after).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}
