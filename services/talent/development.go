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
	query := r.URL.Query()
	query.Del("recommendations")
	data, status, err := a.fetchProgramCatalog(r, query.Encode())
	if err != nil {
		problem(w, r, err)
		return
	}
	switch status {
	case 200:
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

func (a *app) fetchProgramCatalog(r *http.Request, query string) (json.RawMessage, int, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://development-plan:8080/internal/v1/program-catalog?"+query, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("TALENT_DEVELOPMENT_TOKEN"))
	req.Header.Set("X-Actor-Assertion", r.Header.Get("X-Catalog-Assertion"))
	req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	resp, err := a.employee.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var data json.RawMessage
	if resp.StatusCode == 200 {
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&data)
	}
	return data, resp.StatusCode, err
}
