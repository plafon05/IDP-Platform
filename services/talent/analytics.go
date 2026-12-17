package main

import (
	"encoding/json"
	"net/http"
)

func (a *app) analyticsEvents(w http.ResponseWriter, r *http.Request) {
	if !serviceToken(r, "ANALYTICS_TALENT_TOKEN") {
		problem(w, r, errAuth)
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" && !uuid(after) {
		problem(w, r, errInput)
		return
	}
	var payload json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(to_jsonb(e) ORDER BY event_id),'[]') FROM (
 SELECT event_id,event_type,aggregate_id,aggregate_version,schema_version,occurred_at,payload FROM outbox
 WHERE event_type IN ('talent.profile_changed.v1','talent.competency_changed.v1',
 'talent.competency_level_changed.v1','talent.competency_level_changed.v2','talent.career_goal_changed.v1',
 'talent.career_goal_changed.v2','talent.reserve_decision_changed.v1')
 AND (NULLIF($1,'') IS NULL OR event_id>NULLIF($1,'')::uuid) ORDER BY event_id LIMIT 100) e`, after).Scan(&payload)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, payload)
}
