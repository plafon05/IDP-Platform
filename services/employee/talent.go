package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

func talentService(r *http.Request) bool {
	secret := os.Getenv("TALENT_EMPLOYEE_TOKEN")
	return secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) == 1
}

func (a *app) talentScope(w http.ResponseWriter, r *http.Request) {
	if !talentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	var input struct {
		EmployeeID *string `json:"employee_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.EmployeeID != nil && !uuidField(*input.EmployeeID) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}

	i, err := a.assertedActor(r, "talent")
	if errors.Is(err, errActorAssertion) {
		i, err = a.assertedActor(r, "development-plan")
	}
	if err != nil {
		// A valid assertion may refer to a revoked session or a disabled account.
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errActorAssertion) {
			fail(w, r, 401, "UNAUTHORIZED")
		} else {
			fail(w, r, 503, "UNAVAILABLE")
		}
		return
	}
	admin := has(i, "hr_admin") && i.HRDepartment == nil
	if input.EmployeeID == nil {
		if !has(i, "employee") && !has(i, "manager") && !has(i, "hr_admin") {
			fail(w, r, 403, "FORBIDDEN")
			return
		}
		writeJSON(w, 200, map[string]any{"catalog_admin": admin, "actor_id": i.EmployeeID, "is_manager": has(i, "manager"), "is_hr": has(i, "hr_admin")})
		return
	}

	var department, manager *string
	var revision int64
	var active bool
	err = a.db.QueryRow(r.Context(), `SELECT department_id::text,manager_id::text,revision,(active AND hris_employed)
 FROM employees WHERE id=$1`, *input.EmployeeID).Scan(&department, &manager, &revision, &active)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	self := *input.EmployeeID == i.EmployeeID
	manages := !self && has(i, "manager") && manager != nil && *manager == i.EmployeeID
	hrScope := has(i, "hr_admin") && (i.HRDepartment == nil || department != nil && *department == *i.HRDepartment)
	if err != nil || !manages && !hrScope && !(self && (has(i, "employee") || has(i, "manager") || has(i, "hr_admin"))) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	writeJSON(w, 200, map[string]any{"actor_id": i.EmployeeID, "revision": revision, "can_self": self && active && has(i, "employee"), "can_assess": manages && active, "can_reserve": hrScope, "reserve_active": active, "can_read_reserve": hrScope || manages})
}

func (a *app) developmentScope(w http.ResponseWriter, r *http.Request) {
	if !developmentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	var input struct {
		EmployeeID *string `json:"employee_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.EmployeeID != nil && !uuidField(*input.EmployeeID) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}

	i, err := a.assertedActor(r, "development-plan")
	if errors.Is(err, errActorAssertion) {
		i, err = a.assertedActor(r, "talent")
	}
	if err != nil {
		// A valid assertion may refer to a revoked session or a disabled account.
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, errActorAssertion) {
			fail(w, r, 401, "UNAUTHORIZED")
		} else {
			fail(w, r, 503, "UNAVAILABLE")
		}
		return
	}
	admin := has(i, "hr_admin") && i.HRDepartment == nil
	if input.EmployeeID == nil {
		if !has(i, "employee") && !has(i, "manager") && !has(i, "hr_admin") {
			fail(w, r, 403, "FORBIDDEN")
			return
		}
		writeJSON(w, 200, map[string]any{"catalog_admin": admin, "actor_id": i.EmployeeID, "is_manager": has(i, "manager")})
		return
	}

	var department, manager *string
	var revision int64
	var active bool
	err = a.db.QueryRow(r.Context(), `SELECT department_id::text,manager_id::text,revision,(active AND hris_employed)
 FROM employees WHERE id=$1`, *input.EmployeeID).Scan(&department, &manager, &revision, &active)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	self := *input.EmployeeID == i.EmployeeID
	manages := !self && has(i, "manager") && manager != nil && *manager == i.EmployeeID
	hrScope := has(i, "hr_admin") && (i.HRDepartment == nil || department != nil && *department == *i.HRDepartment)
	if err != nil || !manages && !hrScope && !(self && (has(i, "employee") || has(i, "manager") || has(i, "hr_admin"))) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	writeJSON(w, 200, map[string]any{"actor_id": i.EmployeeID, "revision": revision, "can_self": self && active && has(i, "employee"), "can_assess": manages && active})
}

func developmentService(r *http.Request) bool {
	secret := os.Getenv("DEVELOPMENT_EMPLOYEE_TOKEN")
	return secret != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Service-Token")), []byte(secret)) == 1
}
func (a *app) talentSnapshot(w http.ResponseWriter, r *http.Request) {
	if !talentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	after := r.URL.Query().Get("after")
	if after != "" && !uuidField(after) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var query string
	switch r.PathValue("kind") {
	case "personnel":
		query = `SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY employee_id),'[]') FROM (
 SELECT id AS employee_id,hire_id,department_id,manager_id,position,position_id,position_profile_id,(active AND hris_employed) AS active,
 revision AS auth_revision FROM employees WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT 200) p`
	case "departments":
		query = `SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY department_id),'[]') FROM (
 SELECT id AS department_id,name,revision,parent_id FROM departments WHERE ($1::uuid IS NULL OR id>$1) ORDER BY id LIMIT 200) p`
	default:
		fail(w, r, 404, "NOT_FOUND")
		return
	}
	var cursor *string
	if after != "" {
		cursor = &after
	}
	var payload json.RawMessage
	if err := a.db.QueryRow(r.Context(), query, cursor).Scan(&payload); err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, payload)
}

var talentClient = &http.Client{
	Timeout: 3 * time.Second,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func checkTalentProfile(ctx context.Context, id string) (bool, error) {
	secret := os.Getenv("EMPLOYEE_TALENT_TOKEN")
	if secret == "" {
		return false, errors.New("Talent profile lookup unavailable")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://talent:8080/internal/v1/position-profiles/"+id, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("X-Service-Token", secret)
	resp, err := talentClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 204:
		return true, nil
	case 404:
		return false, nil
	default:
		return false, errors.New("Talent profile lookup unavailable")
	}
}

// developmentTargets supplies the current readable set for paginated plan queries.
func (a *app) developmentTargets(w http.ResponseWriter, r *http.Request) {
	if !developmentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	i, err := a.assertedActor(r, "development-plan")
	if err != nil {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	scope := r.URL.Query().Get("scope")
	manager, hr := has(i, "manager"), has(i, "hr_admin")
	switch scope {
	case "":
	case "self":
		manager, hr = false, false
	case "team":
		if !manager {
			fail(w, r, 403, "FORBIDDEN")
			return
		}
		hr = false
	default:
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	rows, err := a.db.Query(r.Context(), `SELECT id::text FROM employees WHERE ($5 AND id=$1) OR ($2 AND manager_id=$1) OR ($3 AND ($4::uuid IS NULL OR department_id=$4))`,
		i.EmployeeID, manager, hr, i.HRDepartment, scope != "team")
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, ids)
}

// ruleManagerScope is a narrow service-to-service check for a queued rule.
func (a *app) ruleManagerScope(w http.ResponseWriter, r *http.Request) {
	if !talentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	employee, manager := r.PathValue("employee"), r.PathValue("manager")
	if !uuidField(employee) || !uuidField(manager) || employee == manager {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var revision int64
	err := a.db.QueryRow(r.Context(), `SELECT e.revision FROM employees e JOIN employees m ON m.id=e.manager_id
 WHERE e.id=$1 AND m.id=$2 AND e.active AND e.hris_employed AND m.active AND m.hris_employed
 AND EXISTS(SELECT 1 FROM accounts a JOIN role_assignments r ON r.account_id=a.id WHERE a.employee_id=m.id AND r.role='manager')`, employee, manager).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 403, "FORBIDDEN")
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]int64{"revision": revision})
}

func (a *app) checkpointManager(w http.ResponseWriter, r *http.Request) {
	if !developmentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	employee := r.PathValue("employee")
	if !uuidField(employee) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var manager *string
	err := a.db.QueryRow(r.Context(), `SELECT (SELECT m.id::text FROM employees e JOIN employees m ON m.id=e.manager_id
 JOIN accounts a ON a.employee_id=m.id JOIN role_assignments r ON r.account_id=a.id AND r.role='manager'
 WHERE e.id=$1 AND m.active AND m.hris_employed)`, employee).Scan(&manager)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]*string{"manager_id": manager})
}

func (a *app) developmentHire(w http.ResponseWriter, r *http.Request) {
	if !developmentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	employee := r.PathValue("employee")
	if !uuidField(employee) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var id, hire string
	var position, department, manager *string
	var active bool
	err := a.db.QueryRow(r.Context(), `SELECT id::text,hire_id::text,position_id::text,department_id::text,manager_id::text,(active AND hris_employed)
 FROM employees WHERE id=$1`, employee).Scan(&id, &hire, &position, &department, &manager, &active)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, 404, "NOT_FOUND")
		return
	}
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	writeJSON(w, 200, map[string]any{"employee_id": id, "hire_id": hire, "position_id": position, "department_id": department, "manager_id": manager, "active": active})
}

func (a *app) adaptationTarget(w http.ResponseWriter, r *http.Request) {
	if !developmentService(r) {
		fail(w, r, 401, "UNAUTHORIZED")
		return
	}
	position, department := r.URL.Query().Get("position_id"), r.URL.Query().Get("department_id")
	if !uuidField(position) || department != "" && !uuidField(department) {
		fail(w, r, 400, "INVALID_INPUT")
		return
	}
	var valid bool
	err := a.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM positions WHERE id=$1)
 AND ($2::text='' OR EXISTS(SELECT 1 FROM departments WHERE id=NULLIF($2,'')::uuid))`, position, department).Scan(&valid)
	if err != nil {
		fail(w, r, 503, "UNAVAILABLE")
		return
	}
	if !valid {
		fail(w, r, 404, "NOT_FOUND")
		return
	}
	w.WriteHeader(http.StatusOK)
}
