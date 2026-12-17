package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (a *app) registerReserve(mux *http.ServeMux, base string) {
	mux.HandleFunc("GET "+base+"reserve/criteria", a.protected(false, a.reserveCriteria))
	mux.HandleFunc("PUT "+base+"reserve/criteria/{id}", a.protected(true, a.saveReserveCriteria))
	mux.HandleFunc("GET "+base+"reserve/candidates/{id}", a.protected(false, a.reserveCandidates))
	mux.HandleFunc("GET "+base+"people/{employee}/reserve/{id}", a.protected(false, a.reserveHistory))
	mux.HandleFunc("POST "+base+"people/{employee}/reserve/{id}/recommend", a.protected(false, a.recommendReserve))
	mux.HandleFunc("POST "+base+"people/{employee}/reserve/{id}/decide", a.protected(false, a.decideReserve))
}

type reserveCriterion struct {
	Version    int   `json:"profile_version"`
	Revision   int64 `json:"revision"`
	Expected   int64 `json:"expected_revision,omitempty"`
	MaxGap     int   `json:"max_gap"`
	MinResults int   `json:"min_results"`
	Active     bool  `json:"active"`
}

func (a *app) reserveCriteria(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsHR && !actor.IsManager {
		problem(w, r, errForbidden)
		return
	}
	var rows json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT coalesce(jsonb_agg(to_jsonb(c) || jsonb_build_object('profile_name',p.name)
 ORDER BY p.name,p.id),'[]') FROM
 (SELECT DISTINCT ON(profile_id) * FROM reserve_criteria ORDER BY profile_id,revision DESC) c
 JOIN position_profiles p ON p.id=c.profile_id WHERE c.active OR $1`, actor.CatalogAdmin).Scan(&rows)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, rows)
}

func (a *app) saveReserveCriteria(w http.ResponseWriter, r *http.Request, actor access) {
	var c reserveCriterion
	if !input(w, r, &c) {
		return
	}
	id, ctx := r.PathValue("id"), r.Context()
	if !uuid(id) || c.Version < 1 || c.Expected < 0 || c.Revision != 0 ||
		c.MaxGap < 0 || c.MaxGap > 1000 || c.MinResults < 0 || c.MinResults > 1000 {
		problem(w, r, errInput)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var version int
	err = tx.QueryRow(ctx, "SELECT version FROM position_profiles WHERE id=$1 FOR UPDATE", id).Scan(&version)
	if err == nil && c.Version > version {
		err = errInput
	}
	var current int64
	if err == nil {
		err = tx.QueryRow(ctx, "SELECT coalesce(max(revision),0) FROM reserve_criteria WHERE profile_id=$1", id).Scan(&current)
	}
	if err == nil && current != c.Expected {
		err = errConflict
	}
	if err == nil {
		c.Revision = current + 1
		_, err = tx.Exec(ctx, `INSERT INTO reserve_criteria(profile_id,profile_version,revision,max_gap,min_results,active,author_id)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, id, c.Version, c.Revision, c.MaxGap, c.MinResults, c.Active, actor.ActorID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	c.Expected = 0
	respond(w, 200, c)
}

type rosterEntry struct {
	Active       bool   `json:"active"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	CanDecide    bool   `json:"can_decide"`
	CanRecommend bool   `json:"can_recommend"`
}

func (a *app) reserveCandidates(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsHR && !actor.IsManager {
		problem(w, r, errForbidden)
		return
	}
	id, after, ctx := r.PathValue("id"), r.URL.Query().Get("after"), r.Context()
	if !uuid(id) || after != "" && !uuid(after) {
		problem(w, r, errInput)
		return
	}
	res, err := a.employeeRequest(ctx, http.MethodGet, "/internal/v1/talent/reserve-roster?after="+after, nil,
		r.Header.Get("X-Actor-Assertion"), r.Header.Get("X-Request-ID"))
	if err != nil {
		problem(w, r, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == 403 {
			err = errForbidden
		} else if res.StatusCode == 401 {
			err = errAuth
		} else {
			err = errors.New("Employee roster unavailable")
		}
		problem(w, r, err)
		return
	}
	var roster []rosterEntry
	if err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&roster); err != nil {
		problem(w, r, err)
		return
	}
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var criteria reserveCriterion
	err = tx.QueryRow(ctx, `SELECT profile_version,revision,max_gap,min_results,active FROM reserve_criteria
 WHERE profile_id=$1 ORDER BY revision DESC LIMIT 1`, id).Scan(&criteria.Version, &criteria.Revision, &criteria.MaxGap, &criteria.MinResults, &criteria.Active)
	if err != nil || !criteria.Active && !actor.CatalogAdmin {
		if err == nil {
			err = errForbidden
		}
		problem(w, r, err)
		return
	}
	data, err := json.Marshal(roster)
	if err != nil {
		problem(w, r, err)
		return
	}
	var items json.RawMessage
	err = tx.QueryRow(ctx, `WITH candidates AS (
 SELECT * FROM jsonb_to_recordset($1) AS r(id uuid,name text,active boolean,can_decide boolean,can_recommend boolean)
 ), facts AS (
 SELECT r.*,gap.items,coalesce(gap.deficit,0) AS gap,coalesce(gap.unknown,0) AS missing,
 evidence.plans,evidence.tests,evidence.courses,coalesce(d.included,false) AS included,coalesce(d.revision,0) AS decision_revision,
 EXISTS(SELECT 1 FROM reserve_recommendations m WHERE m.employee_id=r.id AND m.profile_id=$2 AND m.profile_version=$3) AS manager_recommended
 FROM candidates r
 CROSS JOIN LATERAL (
  SELECT coalesce(jsonb_agg(jsonb_build_object('competency_id',q.competency_id,'name',c.name,'required',q.level,
    'final',f.level,'deficit',CASE WHEN f.level IS NOT NULL THEN greatest(q.level-f.level,0) END) ORDER BY c.name,q.competency_id),'[]') items,
    sum(greatest(q.level-f.level,0)) FILTER(WHERE f.level IS NOT NULL) deficit,count(*) FILTER(WHERE f.level IS NULL) unknown
  FROM profile_requirements q JOIN competencies c ON c.id=q.competency_id
  LEFT JOIN LATERAL (SELECT level FROM assessments WHERE employee_id=r.id AND competency_id=q.competency_id AND mode='final' ORDER BY id DESC LIMIT 1) f ON true
  WHERE q.profile_id=$2 AND q.version=$3
 ) gap
 CROSS JOIN LATERAL (
  SELECT (SELECT count(*) FROM development_projection p WHERE p.employee_id=r.id AND NOT adaptation AND status='completed') plans,
   (SELECT count(*) FROM test_assignments t JOIN test_attempts a ON a.assignment_id=t.id WHERE t.employee_id=r.id AND NOT t.cancelled AND a.finalized_at IS NOT NULL) tests,
   (SELECT count(DISTINCT (m.source_id,l.course_id)) FROM lms_employee_mappings m JOIN lms_results l ON l.source_id=m.source_id AND l.external_id=m.external_id
    WHERE m.employee_id=r.id AND l.completed) courses
 ) evidence
 LEFT JOIN LATERAL (SELECT included,revision FROM reserve_decisions WHERE employee_id=r.id AND profile_id=$2 ORDER BY revision DESC LIMIT 1) d ON true
 )
 SELECT coalesce(jsonb_agg(to_jsonb(f) || jsonb_build_object('screening',
 CASE WHEN NOT active THEN 'inactive' WHEN NOT $6 THEN 'disabled' WHEN missing>0 THEN 'insufficient_data'
 WHEN gap<=$4 AND plans+tests+courses >= $5 THEN 'recommended' ELSE 'not_matched' END) ORDER BY id),'[]')
 FROM facts f WHERE active OR decision_revision>0`, data, id, criteria.Version, criteria.MaxGap, criteria.MinResults, criteria.Active).Scan(&items)
	if err != nil {
		problem(w, r, err)
		return
	}
	var next string
	if len(roster) == 50 {
		next = roster[len(roster)-1].ID
	}
	respond(w, 200, map[string]any{"items": items, "next": next, "criteria": criteria})
}

type reserveCommand struct {
	ID       string `json:"command_id"`
	Version  int    `json:"profile_version"`
	Expected int64  `json:"expected_revision"`
	Included *bool  `json:"included"`
	Reason   string `json:"reason"`
}

func (a *app) reserveHistory(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanReadReserve {
		problem(w, r, errForbidden)
		return
	}
	profile := r.PathValue("id")
	if !uuid(profile) {
		problem(w, r, errInput)
		return
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT jsonb_build_object(
 'decisions', (SELECT coalesce(jsonb_agg(to_jsonb(d) ORDER BY revision DESC),'[]') FROM reserve_decisions d WHERE employee_id=$1 AND profile_id=$2),
 'recommendations', (SELECT coalesce(jsonb_agg(to_jsonb(m) ORDER BY created_at DESC,command_id),'[]') FROM reserve_recommendations m WHERE employee_id=$1 AND profile_id=$2))`,
		r.PathValue("employee"), profile).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *app) recommendReserve(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	a.saveReserveAction(w, r, actor, false)
}

func (a *app) decideReserve(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanReserve {
		problem(w, r, errForbidden)
		return
	}
	a.saveReserveAction(w, r, actor, true)
}

func (a *app) saveReserveAction(w http.ResponseWriter, r *http.Request, actor access, decision bool) {
	var c reserveCommand
	if !input(w, r, &c) {
		return
	}
	c.Reason = strings.TrimSpace(c.Reason)
	employee, profile, ctx := r.PathValue("employee"), r.PathValue("id"), r.Context()
	if !uuid(c.ID) || !uuid(profile) || c.Version < 1 || c.Expected < 0 ||
		decision != (c.Included != nil) || !decision && c.Expected != 0 || !textValid(c.Reason, 2000) {
		problem(w, r, errInput)
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "reserve:"+employee+":"+profile)
	if err != nil {
		problem(w, r, err)
		return
	}
	table := "reserve_recommendations"
	matches := ""
	args := []any{c.ID, employee, profile, actor.ActorID, c.Version, c.Reason}
	if decision {
		table = "reserve_decisions"
		matches = " AND revision=$7 AND included=$8"
		args = append(args, c.Expected+1, *c.Included)
	}
	var same bool
	var data json.RawMessage
	err = tx.QueryRow(ctx, "SELECT employee_id=$2 AND profile_id=$3 AND author_id=$4 AND profile_version=$5 AND reason=$6"+matches+",to_jsonb(t) FROM "+table+" t WHERE command_id=$1", args...).Scan(&same, &data)
	if err == nil {
		if !same {
			problem(w, r, errConflict)
			return
		}
		respond(w, 200, data)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		problem(w, r, err)
		return
	}
	if decision {
		if *c.Included && !actor.ReserveActive {
			problem(w, r, errForbidden)
			return
		}
		var revision int64
		var included bool
		err = tx.QueryRow(ctx, `SELECT coalesce(d.revision,0),coalesce(d.included,false) FROM (VALUES(1)) s(n)
 LEFT JOIN LATERAL(SELECT revision,included FROM reserve_decisions WHERE employee_id=$1 AND profile_id=$2 ORDER BY revision DESC LIMIT 1) d ON true`, employee, profile).Scan(&revision, &included)
		if err == nil && (revision != c.Expected || included == *c.Included) {
			err = errConflict
		}
		if err == nil {
			err = tx.QueryRow(ctx, `INSERT INTO reserve_decisions AS d(command_id,employee_id,profile_id,author_id,profile_version,reason,revision,included)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) RETURNING to_jsonb(d)`, args...).Scan(&data)
		}
		if err == nil {
			err = enqueue(ctx, tx, r, "talent.reserve_decision_changed.v1", employee, c.Expected+1, map[string]any{
				"decision_id": c.ID, "employee_id": employee, "profile_id": profile, "profile_version": c.Version,
				"revision": c.Expected + 1, "included": *c.Included, "author_id": actor.ActorID,
			})
		}
	} else {
		err = tx.QueryRow(ctx, `INSERT INTO reserve_recommendations AS d(command_id,employee_id,profile_id,author_id,profile_version,reason)
 VALUES($1,$2,$3,$4,$5,$6) RETURNING to_jsonb(d)`, args...).Scan(&data)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 201, data)
}
