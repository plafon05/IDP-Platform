package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func uuidField(s string) bool {
	var uuid pgtype.UUID
	return len(s) == 36 && uuid.Scan(s) == nil && uuid.Valid
}

func (a *app) registerIntegrations(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/integrations", a.protected(a.integrationStatus))
	mux.HandleFunc("POST /api/v1/integrations/actions", a.protected(a.integrationAction))
}

func (a *app) integrationStatus(w http.ResponseWriter, r *http.Request, i identity) {
	if !has(i, "hr_admin") || i.HRDepartment != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	offset := 0
	if value := r.URL.Query().Get("offset"); value != "" {
		var err error
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 || offset > 1_000_000 {
			fail(w, r, 400, "INVALID_PAGINATION")
			return
		}
	}
	ctx := r.Context()
	issuer := os.Getenv("OIDC_ISSUER")
	var data json.RawMessage
	err := a.db.QueryRow(ctx, `SELECT jsonb_build_object(
 'source',$1::text,'enabled',$2::boolean,'issuer',$3::text,
 'state',(SELECT to_jsonb(s)-'checkpoint' FROM sync_state s WHERE source=$1),
 'policies',COALESCE((SELECT jsonb_object_agg(field_group,owner) FROM field_source_policies WHERE source=$1),'{}'),
 'records',COALESCE((SELECT jsonb_agg(to_jsonb(r) ORDER BY received_at DESC,record_id) FROM
 (SELECT record_id,external_id,status,payload,detail,received_at FROM hris_records
 WHERE source=$1 AND status IN ('conflict','difference') ORDER BY received_at DESC,record_id LIMIT 20 OFFSET $4) r),'[]'),
 'total',(SELECT count(*) FROM hris_records WHERE source=$1 AND status IN ('conflict','difference')))`,
		a.hris.source, a.hris.client != nil, issuer, offset).Scan(&data)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, data)
}

type integrationAction struct {
	Action        string `json:"action"`
	ExternalID    string `json:"external_id"`
	InternalID    string `json:"internal_id"`
	Position      string `json:"position_code"`
	PositionID    string `json:"position_id"`
	Qualification string `json:"qualification_code"`
	Group         string `json:"group"`
	Owner         string `json:"owner"`
	RecordID      string `json:"record_id"`
}

var errIntegrationInput = errors.New("invalid integration action")

func (a *app) integrationAction(w http.ResponseWriter, r *http.Request, i identity) {
	if !has(i, "hr_admin") || i.HRDepartment != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	var in integrationAction
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	defer tx.Rollback(ctx)
	scope, err := lockHR(ctx, tx, i)
	if errors.Is(err, pgx.ErrNoRows) || scope != nil {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	if in.Action == "sync" && a.hris.client == nil {
		fail(w, r, 409, "HRIS_DISABLED")
		return
	}
	operation := r.Header.Get("X-Request-ID")
	outcome, err := a.applyIntegrationAction(ctx, tx, in, i.AccountID, operation)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		var pgerr *pgconn.PgError
		switch {
		case errors.Is(err, errIntegrationInput):
			fail(w, r, 400, "INVALID_INPUT")
		case errors.Is(err, pgx.ErrNoRows), errors.As(err, &pgerr) && (pgerr.Code == "23505" || pgerr.Code == "23503"):
			fail(w, r, 409, "CONFLICT")
		default:
			fail(w, r, 503, "UNAVAILABLE")
		}
		return
	}
	if in.Action == "sync" {
		select {
		case a.hris.retry <- operation:
		default:
		}
	}
	writeJSON(w, 200, outcome)
}

func (a *app) applyIntegrationAction(ctx context.Context, tx pgx.Tx, in integrationAction, actor, operation string) (map[string]any, error) {
	source := a.hris.source
	var err error
	switch in.Action {
	case "sync":
	case "bind-iam", "unbind-iam":
		issuer := os.Getenv("OIDC_ISSUER")
		if issuer == "" || !externalKey(in.ExternalID) || !uuidField(in.InternalID) {
			return nil, errIntegrationInput
		}
		if in.Action == "bind-iam" {
			var account string
			if err = tx.QueryRow(ctx, "SELECT id::text FROM accounts WHERE employee_id=$1", in.InternalID).Scan(&account); err != nil {
				return nil, err
			}
			tag, e := tx.Exec(ctx, `INSERT INTO external_identities(issuer,subject,account_id) VALUES($1,$2,$3)
   ON CONFLICT(issuer,subject) DO UPDATE SET subject=excluded.subject WHERE external_identities.account_id=excluded.account_id`, issuer, in.ExternalID, account)
			err = e
			if err == nil && tag.RowsAffected() == 0 {
				err = pgx.ErrNoRows
			}
		} else {
			// A current administrator must retain their own binding during OIDC operation.
			tag, e := tx.Exec(ctx, `DELETE FROM external_identities x USING accounts a WHERE x.account_id=a.id AND x.issuer=$1
   AND x.subject=$2 AND a.employee_id=$3 AND ($4::uuid IS NULL OR a.id<>$4)`, issuer, in.ExternalID, in.InternalID, oidcActor(a.oidc(), actor))
			err = e
			if err == nil && tag.RowsAffected() == 0 {
				err = pgx.ErrNoRows
			}
		}
	case "bind-employee", "bind-department":
		if !externalKey(in.ExternalID) || !uuidField(in.InternalID) {
			return nil, errIntegrationInput
		}
		stmt := `INSERT INTO external_employee_mappings(source,external_id,employee_id) VALUES($1,$2,$3)
  ON CONFLICT(source,external_id) DO UPDATE SET external_id=excluded.external_id WHERE external_employee_mappings.employee_id=excluded.employee_id`
		if in.Action == "bind-department" {
			stmt = `INSERT INTO external_department_mappings(source,external_id,department_id) VALUES($1,$2,$3)
   ON CONFLICT(source,external_id) DO UPDATE SET external_id=excluded.external_id WHERE external_department_mappings.department_id=excluded.department_id`
		}
		tag, e := tx.Exec(ctx, stmt, source, in.ExternalID, in.InternalID)
		err = e
		if err == nil && tag.RowsAffected() == 0 {
			err = pgx.ErrNoRows
		}
		if err == nil && in.Action == "bind-department" {
			err = a.hris.retryDepartments(ctx, tx, operation)
		}
	case "map-position":
		if !externalKey(in.Position) || len(in.Position) > 200 || in.Qualification != "" && !externalKey(in.Qualification) || !uuidField(in.InternalID) {
			return nil, errIntegrationInput
		}
		found, checkErr := a.profileExists(ctx, in.InternalID)
		if checkErr != nil {
			return nil, checkErr
		}
		if !found {
			return nil, errIntegrationInput
		}
		positionID := in.PositionID
		if positionID == "" {
			// Older callers supplied only the external code and the Talent profile.
			var level *string
			if in.Qualification != "" {
				level = &in.Qualification
			}
			legacyID, e := ensurePosition(ctx, tx, in.Position, level)
			if e != nil {
				return nil, e
			}
			positionID = *legacyID
		} else {
			var exists bool
			if !uuidField(positionID) {
				return nil, errIntegrationInput
			}
			if e := tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM positions WHERE id=$1)", positionID).Scan(&exists); e != nil {
				return nil, e
			}
			if !exists {
				return nil, errIntegrationInput
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO position_profile_mappings(source,position_code,qualification_code,profile_id,position_id) VALUES($1,$2,$3,$4,$5)
  ON CONFLICT(source,position_code,qualification_code) DO UPDATE SET profile_id=excluded.profile_id,position_id=excluded.position_id`, source, in.Position, in.Qualification, in.InternalID, positionID)
	case "policy":
		if in.Owner != "LOCAL" && in.Owner != "HRIS" {
			return nil, errIntegrationInput
		}
		switch in.Group {
		case "name", "organization", "position", "employment":
		default:
			return nil, errIntegrationInput
		}
		_, err = tx.Exec(ctx, `INSERT INTO field_source_policies(source,field_group,owner) VALUES($1,$2,$3)
  ON CONFLICT(source,field_group) DO UPDATE SET owner=excluded.owner`, source, in.Group, in.Owner)
	case "retry-record", "create-record", "accept-local":
		if !externalKey(in.RecordID) {
			return nil, errIntegrationInput
		}
		var payload []byte
		var status string
		var createRequested bool
		err = tx.QueryRow(ctx, `SELECT payload,status,COALESCE(detail->>'create_requested'='true',false) FROM hris_records WHERE source=$1 AND record_id=$2
  AND status IN ('conflict','difference') FOR UPDATE`, source, in.RecordID).Scan(&payload, &status, &createRequested)
		if err != nil {
			return nil, err
		}
		var record hrisRecord
		if err = json.Unmarshal(payload, &record); err != nil {
			return nil, err
		}
		var outcome review
		if in.Action == "accept-local" {
			if status != "difference" {
				return nil, errIntegrationInput
			}
			_, err = tx.Exec(ctx, "UPDATE hris_records SET status='resolved',resolved_by=$3 WHERE source=$1 AND record_id=$2", source, record.RecordID, actor)
			return map[string]any{"status": "resolved"}, err
		}
		outcome, err = a.hris.dispatch(ctx, tx, record, applyOptions{create: in.Action == "create-record" || createRequested, actor: &actor, operation: operation})
		if err != nil {
			return nil, err
		}
		err = a.hris.saveReview(ctx, tx, record, outcome, &actor)
		if err == nil && record.Target == "ORGANIZATION" && outcome.Status != "conflict" {
			err = a.hris.retryDepartments(ctx, tx, operation)
		}
		return map[string]any{"status": outcome.Status, "detail": outcome.Detail}, err
	default:
		return nil, errIntegrationInput
	}
	return map[string]any{"status": "accepted"}, err
}

func oidcActor(oidc bool, actor string) *string {
	if oidc {
		return &actor
	}
	return nil
}
