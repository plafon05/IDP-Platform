package main

import (
	"context"
	"errors"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5"
)

func (a *app) oidc() bool { return os.Getenv("AUTH_MODE") == "OIDC" }

type externalIdentity struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
}

func (a *app) loadExternal(ctx context.Context, external externalIdentity) (identity, error) {
	if !a.oidc() || external.Issuer != os.Getenv("OIDC_ISSUER") || !externalKey(external.Subject) {
		return identity{}, pgx.ErrNoRows
	}
	var i identity
	err := a.db.QueryRow(ctx, `SELECT a.id::text,e.id::text,e.full_name,a.email,e.revision
 FROM external_identities x JOIN accounts a ON x.account_id=a.id JOIN employees e ON e.id=a.employee_id
 WHERE x.issuer=$1 AND x.subject=$2 AND e.active AND e.hris_employed`, external.Issuer, external.Subject).
		Scan(&i.AccountID, &i.EmployeeID, &i.Name, &i.Email, &i.Revision)
	if err != nil {
		return i, err
	}
	i.External = &external
	return a.loadRoles(ctx, i)
}

func (a *app) externalContext(w http.ResponseWriter, r *http.Request) {
	var external externalIdentity
	if !decode(w, r, &external) {
		return
	}
	i, err := a.loadExternal(r.Context(), external)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, i)
}

// lockHR rechecks the authorization inside personnel write transactions.
func lockHR(ctx context.Context, tx pgx.Tx, i identity) (*string, error) {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(820115)"); err != nil {
		return nil, err
	}
	var scope *string
	base := `SELECT ra.department_id::text FROM role_assignments ra JOIN accounts a ON a.id=ra.account_id
 JOIN employees e ON e.id=a.employee_id WHERE a.id=$1 AND ra.role='hr_admin' AND e.active AND e.hris_employed AND `
	if i.External != nil {
		err := tx.QueryRow(ctx, base+`EXISTS(SELECT 1 FROM external_identities x WHERE x.account_id=a.id AND x.issuer=$2 AND x.subject=$3) FOR SHARE OF e,ra`, i.AccountID, i.External.Issuer, i.External.Subject).Scan(&scope)
		return scope, err
	}
	err := tx.QueryRow(ctx, base+`a.confirmed AND EXISTS(SELECT 1 FROM sessions s WHERE s.account_id=a.id AND s.id=$2 AND NOT s.revoked AND s.absolute_expires_at>now() FOR SHARE) FOR SHARE OF e,ra`, i.AccountID, i.SessionID).Scan(&scope)
	return scope, err
}
