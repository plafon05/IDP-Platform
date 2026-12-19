package main

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"os"

	"github.com/jackc/pgx/v5"
)

func notificationService(r *http.Request) bool {
	secret := os.Getenv("NOTIFICATION_EMPLOYEE_TOKEN")
	return secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) == 1
}

func (a *app) notificationScope(w http.ResponseWriter, r *http.Request) {
	if !notificationService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	actor, err := a.assertedActor(r, "notification")
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errActorAssertion) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]any{"employee_id": actor.EmployeeID, "catalog_admin": has(actor, "hr_admin") && actor.HRDepartment == nil})
}

func (a *app) notificationRecipient(w http.ResponseWriter, r *http.Request) {
	if !notificationService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	employee := r.PathValue("employee")
	if !uuidField(employee) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var manager, email *string
	var active bool
	err := a.db.QueryRow(r.Context(), `SELECT e.active AND e.hris_employed,
 (SELECT a.email FROM accounts a WHERE a.employee_id=e.id AND a.confirmed AND e.active AND e.hris_employed),
 (SELECT m.id::text FROM employees m JOIN accounts a ON a.employee_id=m.id JOIN role_assignments r ON r.account_id=a.id AND r.role='manager'
 WHERE m.id=e.manager_id AND m.active AND m.hris_employed)
 FROM employees e WHERE e.id=$1`, employee).Scan(&active, &email, &manager)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, 200, map[string]bool{"active": false})
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]any{"active": active, "email": email, "manager_id": manager})
}

func (a *app) adaptationAdmins(w http.ResponseWriter, r *http.Request) {
	if !notificationService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	var recipients []string
	err := a.db.QueryRow(r.Context(), `SELECT ARRAY(
 SELECT e.id::text FROM employees e JOIN accounts a ON a.employee_id=e.id
 JOIN role_assignments r ON r.account_id=a.id
 WHERE r.role='hr_admin' AND r.department_id IS NULL AND e.active AND e.hris_employed
 ORDER BY e.id)`).Scan(&recipients)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, recipients)
}
