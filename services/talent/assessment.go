package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type assessment struct {
	versionRef
	CompetencyID string `json:"competency_id"`
	Level        int    `json:"level"`
	Basis        string `json:"basis"`
	Mode         string `json:"mode"`
	RequestID    string `json:"request_id"`
}

func (a *app) assess(w http.ResponseWriter, r *http.Request, allowed access) {
	var in assessment
	if !input(w, r, &in) {
		return
	}
	in.Basis = strings.TrimSpace(in.Basis)
	in.ProfileID = strings.ToLower(in.ProfileID)
	in.CompetencyID = strings.ToLower(in.CompetencyID)
	if !uuid(in.RequestID) || !uuid(in.CompetencyID) || !uuid(in.ProfileID) || in.Version < 1 || in.Level < 1 || in.Level > 20 ||
		len([]rune(in.Basis)) > 2000 || strings.ContainsRune(in.Basis, 0) {
		problem(w, r, errInput)
		return
	}
	switch in.Mode {
	case "self":
		if !allowed.CanSelf {
			problem(w, r, errForbidden)
			return
		}
	case "pending", "final":
		if !allowed.CanAssess {
			problem(w, r, errForbidden)
			return
		}
		if in.Basis == "" {
			problem(w, r, errInput)
			return
		}
	default:
		problem(w, r, errInput)
		return
	}
	a.writeAssessment(w, r, allowed, in, nil)
}

func (a *app) decide(w http.ResponseWriter, r *http.Request, allowed access) {
	if !allowed.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	pending, err := strconv.ParseInt(r.PathValue("assessment"), 10, 64)
	var in struct {
		Decision  string `json:"decision"`
		Basis     string `json:"basis"`
		RequestID string `json:"request_id"`
	}
	if !input(w, r, &in) {
		return
	}
	if err != nil || pending < 1 || !uuid(in.RequestID) || !textValid(in.Basis, 2000) || in.Decision != "confirm" && in.Decision != "reject" {
		problem(w, r, errInput)
		return
	}
	mode := "final"
	if in.Decision == "reject" {
		mode = "rejected"
	}
	a.writeAssessment(w, r, allowed, assessment{Mode: mode, Basis: strings.TrimSpace(in.Basis), RequestID: in.RequestID}, &pending)
}

func (a *app) writeAssessment(w http.ResponseWriter, r *http.Request, allowed access, in assessment, pending *int64) {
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
	if pending != nil {
		err = tx.QueryRow(ctx, `SELECT competency_id::text,level,profile_id::text,profile_version
 FROM assessments WHERE id=$1 AND employee_id=$2 AND mode='pending'`, *pending, employee).
			Scan(&in.CompetencyID, &in.Level, &in.ProfileID, &in.Version)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	resolves := (*string)(nil)
	if pending != nil {
		value := strconv.FormatInt(*pending, 10)
		resolves = &value
	}
	var id string
	var same bool
	err = tx.QueryRow(ctx, `SELECT id::text,employee_id=$2 AND author_id=$3 AND competency_id=$4 AND level=$5 AND
 mode=$6 AND basis=$7 AND profile_id=$8 AND profile_version=$9 AND resolves_id IS NOT DISTINCT FROM $10::bigint
 FROM assessments WHERE request_id=$1`, in.RequestID, employee, allowed.ActorID,
		in.CompetencyID, in.Level, in.Mode, in.Basis, in.ProfileID, in.Version, pending).Scan(&id, &same)
	switch {
	case err == nil && same:
		respond(w, 200, map[string]string{"id": id})
		return
	case err == nil:
		problem(w, r, errConflict)
		return
	case !errors.Is(err, pgx.ErrNoRows):
		problem(w, r, err)
		return
	}
	if pending == nil {
		err = verifyProfileForAssessment(ctx, tx, employee, position.Current, in.versionRef)
	} else {
		var latest int64
		err = tx.QueryRow(ctx, `SELECT id FROM assessments WHERE employee_id=$1 AND competency_id=$2 AND mode<>'self' ORDER BY id DESC LIMIT 1`,
			employee, in.CompetencyID).Scan(&latest)
		if err == nil && latest != *pending {
			err = errConflict
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var sequence int64
	var created time.Time
	err = tx.QueryRow(ctx, `INSERT INTO assessments(request_id,employee_id,competency_id,level,mode,author_id,basis,profile_id,profile_version,resolves_id)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id,created_at`, in.RequestID, employee, in.CompetencyID, in.Level,
		in.Mode, allowed.ActorID, in.Basis, in.ProfileID, in.Version, pending).Scan(&sequence, &created)
	if err == nil && in.Mode != "self" {
		event := map[string]string{
			"pending": "talent.competency_level_pending.v1", "final": "talent.competency_level_changed.v1", "rejected": "talent.competency_level_rejected.v1",
		}[in.Mode]
		err = enqueue(ctx, tx, r, event, employee, sequence, map[string]any{
			"employee_id": employee, "author_id": allowed.ActorID, "competency_id": in.CompetencyID,
			"level": in.Level, "mode": in.Mode, "record_id": strconv.FormatInt(sequence, 10),
			"profile_id": in.ProfileID, "profile_version": in.Version, "resolves_id": resolves,
			"method": "manager", "assessed_at": created,
		})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 201, map[string]string{"id": strconv.FormatInt(sequence, 10)})
}

func verifyProfileForAssessment(ctx context.Context, tx pgx.Tx, employee string, current *versionRef, selected versionRef) error {
	if current != nil && *current == selected {
		var latest int
		err := tx.QueryRow(ctx, "SELECT version FROM position_profiles WHERE id=$1 FOR SHARE", selected.ProfileID).Scan(&latest)
		if err != nil {
			return err
		}
		if latest == selected.Version {
			return nil
		}
	}
	goal, _, err := loadGoal(ctx, tx, employee)
	if err != nil {
		return err
	}
	if goal != nil && *goal == selected {
		return nil
	}
	return errConflict
}
