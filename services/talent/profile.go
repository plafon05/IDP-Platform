package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/talent/internal/domain/skillgap"
)

type positionReport struct {
	versionRef
	Name string         `json:"name"`
	Gap  []skillgap.Row `json:"gap"`
}

type employeePosition struct {
	Position   string      `json:"position"`
	PositionID *string     `json:"position_id"`
	Department *string     `json:"department"`
	SyncedAt   time.Time   `json:"synced_at"`
	Mapping    string      `json:"mapping"`
	Current    *versionRef `json:"-"`
}

func loadPosition(ctx context.Context, tx pgx.Tx, employee string, revision int64, lock bool) (employeePosition, error) {
	var result employeePosition
	var assigned, matched *string
	var version *int
	var projectionRevision int64
	query := `SELECT e.position,e.position_id::text,d.name,e.synced_at,e.profile_id::text,p.id::text,p.version,e.revision
 FROM employee_projection e LEFT JOIN department_projection d ON d.department_id=e.department_id
 LEFT JOIN position_profiles p ON p.id=e.profile_id WHERE e.employee_id=$1`
	if lock {
		query += " FOR UPDATE OF e"
	}
	err := tx.QueryRow(ctx, query, employee).Scan(&result.Position, &result.PositionID, &result.Department, &result.SyncedAt,
		&assigned, &matched, &version, &projectionRevision)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && projectionRevision != revision {
		return result, errProjection
	}
	if err != nil {
		return result, err
	}
	switch {
	case assigned == nil:
		result.Mapping = "unassigned"
	case matched == nil:
		result.Mapping = "unknown"
	default:
		result.Mapping = "matched"
		result.Current = &versionRef{ProfileID: *matched, Version: *version}
	}
	return result, nil
}

func loadGoal(ctx context.Context, tx pgx.Tx, employee string) (*versionRef, int64, error) {
	var ref versionRef
	var revision int64
	err := tx.QueryRow(ctx, "SELECT profile_id::text,version,revision FROM career_goals WHERE employee_id=$1 AND ended_at IS NULL", employee).
		Scan(&ref.ProfileID, &ref.Version, &revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, 0, nil
	}
	return &ref, revision, err
}

func levelsFor(ctx context.Context, tx pgx.Tx, employee string, current, goal *versionRef) (map[string]skillgap.Levels, error) {
	var profile, target *string
	var version, targetVersion *int
	if current != nil {
		profile, version = &current.ProfileID, &current.Version
	}
	if goal != nil {
		target, targetVersion = &goal.ProfileID, &goal.Version
	}
	rows, err := tx.Query(ctx, `WITH relevant AS (
 SELECT competency_id FROM profile_requirements WHERE (profile_id=$2 AND version=$3) OR (profile_id=$4 AND version=$5)
 )
 SELECT competency_id::text,
 (SELECT level FROM assessments a WHERE a.employee_id=$1 AND a.competency_id=r.competency_id AND mode='self' ORDER BY id DESC LIMIT 1),
 (SELECT level FROM assessments a WHERE a.employee_id=$1 AND a.competency_id=r.competency_id AND mode='final' ORDER BY id DESC LIMIT 1),
 CASE WHEN latest.mode='pending' THEN latest.level END, CASE WHEN latest.mode='pending' THEN latest.id::text END
 FROM (SELECT DISTINCT competency_id FROM relevant) r
 LEFT JOIN LATERAL (SELECT id,mode,level FROM assessments a WHERE a.employee_id=$1 AND a.competency_id=r.competency_id
 AND mode<>'self' ORDER BY id DESC LIMIT 1) latest ON true`, employee, profile, version, target, targetVersion)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[string]skillgap.Levels)
	for rows.Next() {
		var id string
		var level skillgap.Levels
		if err := rows.Scan(&id, &level.Self, &level.Final, &level.Pending, &level.PendingID); err != nil {
			return nil, err
		}
		result[id] = level
	}
	return result, rows.Err()
}

func buildReport(ctx context.Context, tx pgx.Tx, ref *versionRef, levels map[string]skillgap.Levels) (*positionReport, error) {
	if ref == nil {
		return nil, nil
	}
	var name string
	if err := tx.QueryRow(ctx, "SELECT name FROM position_profiles WHERE id=$1", ref.ProfileID).Scan(&name); err != nil {
		return nil, err
	}
	requirements, err := profileData(ctx, tx, *ref)
	if err != nil {
		return nil, err
	}
	return &positionReport{versionRef: *ref, Name: name, Gap: skillgap.Calculate(requirements, levels)}, nil
}

func (a *app) talentProfile(w http.ResponseWriter, r *http.Request, allowed access) {
	ctx, employee := r.Context(), r.PathValue("employee")
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	position, err := loadPosition(ctx, tx, employee, allowed.Revision, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	goal, goalRevision, err := loadGoal(ctx, tx, employee)
	if err != nil {
		problem(w, r, err)
		return
	}
	levels, err := levelsFor(ctx, tx, employee, position.Current, goal)
	if err != nil {
		problem(w, r, err)
		return
	}
	current, err := buildReport(ctx, tx, position.Current, levels)
	if err != nil {
		problem(w, r, err)
		return
	}
	target, err := buildReport(ctx, tx, goal, levels)
	if err != nil {
		problem(w, r, err)
		return
	}
	var transitions json.RawMessage = []byte("[]")
	if current != nil {
		err = tx.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(jsonb_build_object('profile_id',p.id,'name',p.name,'version',p.version,
 'description',t.description) ORDER BY p.name,p.id),'[]') FROM career_transitions t JOIN position_profiles p ON p.id=t.to_profile_id
 WHERE t.from_profile_id=$1`, current.ProfileID).Scan(&transitions)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var plans json.RawMessage
	err = tx.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(p) ORDER BY occurred_at DESC,plan_id),'[]') FROM (
 SELECT plan_id,adaptation,status,progress,occurred_at,synced_at FROM development_projection WHERE employee_id=$1 AND status<>'draft'
 ORDER BY occurred_at DESC,plan_id LIMIT 50) p`, employee).Scan(&plans)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"development": plans, "employee_id": employee, "personnel": position, "current": current, "target": target,
		"goal_revision": goalRevision, "transitions": transitions, "can_self": allowed.CanSelf, "can_assess": allowed.CanAssess})
}

func (a *app) history(w http.ResponseWriter, r *http.Request, _ access) {
	cursor := r.URL.Query().Get("before")
	var before *int64
	if cursor != "" {
		parsed, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || parsed < 1 {
			problem(w, r, errInput)
			return
		}
		before = &parsed
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg((to_jsonb(a)-'request_id'-'employee_id') ||
 jsonb_build_object('id',a.id::text,'resolves_id',a.resolves_id::text) ORDER BY a.id DESC),'[]') FROM
 (SELECT * FROM assessments WHERE employee_id=$1 AND ($2::bigint IS NULL OR id<$2) ORDER BY id DESC LIMIT 50) a`,
		r.PathValue("employee"), before).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *app) saveGoal(w http.ResponseWriter, r *http.Request, allowed access) {
	if !allowed.CanSelf {
		problem(w, r, errForbidden)
		return
	}
	var in struct {
		versionRef
		Revision *int64 `json:"revision"`
	}
	if !input(w, r, &in) {
		return
	}
	if !uuid(in.ProfileID) || in.Version < 1 || in.Revision == nil || *in.Revision < 0 {
		problem(w, r, errInput)
		return
	}
	ctx, employee := r.Context(), r.PathValue("employee")
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	position, err := loadPosition(ctx, tx, employee, allowed.Revision, true)
	if err != nil {
		problem(w, r, err)
		return
	}
	current, revision, err := loadGoal(ctx, tx, employee)
	if err != nil {
		problem(w, r, err)
		return
	}
	if current != nil && *current == in.versionRef {
		w.WriteHeader(204)
		return
	}
	if revision != *in.Revision || position.Current == nil {
		problem(w, r, errConflict)
		return
	}
	var version int
	err = tx.QueryRow(ctx, `SELECT p.version FROM career_transitions t JOIN position_profiles p ON p.id=t.to_profile_id
 WHERE t.from_profile_id=$1 AND p.id=$2 FOR SHARE OF p,t`, position.Current.ProfileID, in.ProfileID).Scan(&version)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && version != in.Version {
		err = errConflict
	}
	var id string
	var previous *string
	var started time.Time
	if err == nil {
		err = tx.QueryRow(ctx, `SELECT GREATEST(clock_timestamp(),max(started_at)+interval '1 microsecond')
 FROM career_goals WHERE employee_id=$1`, employee).Scan(&started)
	}
	if err == nil && current != nil {
		err = tx.QueryRow(ctx, `UPDATE career_goals SET ended_at=$2 WHERE employee_id=$1 AND ended_at IS NULL
 RETURNING id::text`, employee, started).Scan(&previous)
	}
	if err == nil {
		revision++
		err = tx.QueryRow(ctx, `INSERT INTO career_goals(employee_id,profile_id,version,revision,started_at)
 VALUES($1,$2,$3,$4,$5) RETURNING id::text`, employee, in.ProfileID, version, revision, started).Scan(&id)
	}
	if err == nil {
		err = enqueue(ctx, tx, r, "talent.career_goal_changed.v2", employee, revision, map[string]any{
			"employee_id": employee, "profile_id": in.ProfileID, "version": version, "author_id": allowed.ActorID,
			"goal_id": id, "previous_goal_id": previous, "started_at": started,
		})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	w.WriteHeader(204)
}

func (a *app) careerGoalHistory(w http.ResponseWriter, r *http.Request, _ access) {
	var before *int64
	if cursor := r.URL.Query().Get("before"); cursor != "" {
		revision, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || revision < 1 {
			problem(w, r, errInput)
			return
		}
		before = &revision
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(g) ORDER BY revision DESC),'[]') FROM (
 SELECT g.id,g.profile_id,g.version,g.revision,g.started_at,g.ended_at,p.name
 FROM career_goals g JOIN position_profiles p ON p.id=g.profile_id
 WHERE g.employee_id=$1 AND ($2::bigint IS NULL OR g.revision<$2)
 ORDER BY g.revision DESC LIMIT 50) g`, r.PathValue("employee"), before).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}
