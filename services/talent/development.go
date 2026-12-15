package main

import (
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"io"
	"net/http"
	"os"
	"time"
)

// developmentBasis captures all requirements and the active goal period in one read snapshot.
func (a *app) developmentBasis(w http.ResponseWriter, r *http.Request, allowed access) {
	if !allowed.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	tx, err := a.db.BeginTx(r.Context(), pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	employee := r.PathValue("employee")
	position, err := loadPosition(r.Context(), tx, employee, allowed.Revision, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	goal, _, err := loadGoal(r.Context(), tx, employee)
	if err != nil {
		problem(w, r, err)
		return
	}
	levels, err := levelsFor(r.Context(), tx, employee, position.Current, goal)
	if err != nil {
		problem(w, r, err)
		return
	}
	current, err := buildReport(r.Context(), tx, position.Current, levels)
	if err != nil {
		problem(w, r, err)
		return
	}
	target, err := buildReport(r.Context(), tx, goal, levels)
	if err != nil {
		problem(w, r, err)
		return
	}
	var period json.RawMessage
	err = tx.QueryRow(r.Context(), `SELECT (SELECT to_jsonb(g) FROM (
 SELECT id,profile_id,version,revision,started_at FROM career_goals WHERE employee_id=$1 AND ended_at IS NULL) g)`, employee).Scan(&period)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"employee_id": employee, "captured_at": time.Now().UTC(), "personnel_revision": allowed.Revision,
		"position_id": position.PositionID, "career_goal": period, "current": current, "target": target})
}

// programCatalog delegates the actor to the owner of the program library.
func (a *app) programCatalog(w http.ResponseWriter, r *http.Request, _ access) {
	req, err := http.NewRequestWithContext(r.Context(), "GET", "http://development-plan:8080/internal/v1/program-catalog?"+r.URL.RawQuery, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	req.Header.Set("X-Service-Token", os.Getenv("TALENT_DEVELOPMENT_TOKEN"))
	req.Header.Set("X-Actor-Assertion", r.Header.Get("X-Actor-Assertion"))
	req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	response, err := a.employee.Do(req)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 200:
		var data json.RawMessage
		if err = json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&data); err != nil {
			problem(w, r, err)
			return
		}
		respond(w, 200, data)
	case 400:
		problem(w, r, errInput)
	case 401:
		problem(w, r, errAuth)
	case 403:
		problem(w, r, errForbidden)
	default:
		problem(w, r, errors.New("Development catalog unavailable"))
	}
}
