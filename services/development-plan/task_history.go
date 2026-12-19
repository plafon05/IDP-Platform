package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (a *app) taskHistory(w http.ResponseWriter, r *http.Request, _ access) {
	id, taskID := r.PathValue("id"), r.PathValue("task")
	if !uuid(id) || !uuid(taskID) {
		problem(w, r, errInput)
		return
	}
	p, err := loadPlan(r.Context(), a.db, id, false)
	var actor access
	if err == nil {
		actor, err = a.planAccess(r, p)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var history json.RawMessage
	err = a.db.QueryRow(r.Context(), `
WITH snapshots AS (
 SELECT revision,actor_id,occurred_at,action,reason,
  (SELECT jsonb_build_object('stage_id',s->>'id','task',t)
   FROM jsonb_array_elements(snapshot->'content'->'stages') s
   CROSS JOIN LATERAL jsonb_array_elements(s->'tasks') t WHERE t->>'id'=$2) AS entry
 FROM plan_revisions
 WHERE plan_id=$1 AND revision<=$4 AND ($3 OR snapshot->>'shared'='true' OR snapshot->>'status'<>'draft')
), changes AS (
 SELECT *,lag(entry) OVER (ORDER BY revision) AS prior FROM snapshots
)
SELECT jsonb_agg(jsonb_build_object(
 'revision',revision,'actor_id',actor_id,'occurred_at',occurred_at,'reason',reason,
 'actor_kind',CASE WHEN action='submit' AND entry->'task'->>'criterion'='lms_result' THEN 'lms'
                   WHEN action='submit' AND entry->'task'->>'criterion'='test_result' THEN 'talent'
                   WHEN action='assign' AND revision=1 AND $5 THEN 'system' ELSE 'employee' END,
 'action',CASE WHEN entry IS NULL THEN 'removed' WHEN prior IS NULL THEN 'added'
               WHEN action IN ('review','submit','assign') THEN action ELSE 'edited' END,
 'before',prior->'task','after',entry->'task'
 ) ORDER BY revision) FROM changes WHERE entry IS DISTINCT FROM prior`, id, strings.ToLower(taskID), actor.ActorID != p.Employee, p.Revision, p.Hire != nil).Scan(&history)
	if err == nil && history == nil {
		err = pgx.ErrNoRows
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, history)
}
