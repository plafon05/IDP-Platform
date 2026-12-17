package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errForbidden = errors.New("scope denied")
var errUnauthorized = errors.New("session unavailable")
var errInput = errors.New("invalid input")

type app struct {
	db          *pgxpool.Pool
	client      *http.Client
	streamReady func(context.Context) bool
	reports     *reportStore
}

type employeeLabel struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	DepartmentID *string `json:"department_id"`
	Department   *string `json:"department"`
	PositionID   *string `json:"position_id"`
	Position     string  `json:"position"`
}
type access struct {
	Account   string          `json:"account_id"`
	Employees []employeeLabel `json:"employees"`
}

func (a *app) scope(ctx context.Context, r *http.Request, account string) (access, error) {
	var identity access
	path := "http://employee:8080/internal/v1/analytics/scope"
	if account != "" {
		path += "?" + url.Values{"account": {account}}.Encode()
	} else {
		token := os.Getenv("INTERNAL_SERVICE_TOKEN")
		if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(r.Header.Get("X-Service-Token"))) != 1 || r.Header.Get("X-Actor-Assertion") == "" {
			return identity, errUnauthorized
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return identity, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("ANALYTICS_EMPLOYEE_TOKEN"))
	if account == "" {
		req.Header.Set("X-Actor-Assertion", r.Header.Get("X-Actor-Assertion"))
		req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	}
	res, err := a.client.Do(req)
	if err != nil {
		return identity, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401:
		return identity, errUnauthorized
	case 403:
		return identity, errForbidden
	case 200:
	default:
		return identity, errors.New("Employee scope unavailable")
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&identity); err != nil {
		return identity, err
	}
	if !uuid(identity.Account) || account != "" && identity.Account != account || identity.Employees == nil {
		return identity, errors.New("invalid Employee scope")
	}
	for _, person := range identity.Employees {
		if !uuid(person.ID) {
			return identity, errors.New("invalid Employee scope member")
		}
	}
	return identity, nil
}

type filters struct {
	Department string `json:"department_id,omitempty"`
	Position   string `json:"position_id,omitempty"`
	Employee   string `json:"employee_id,omitempty"`
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
}

func (f filters) bounds(now time.Time) (*time.Time, time.Time, error) {
	for _, id := range []string{f.Department, f.Position, f.Employee} {
		if !optionalID(id) {
			return nil, time.Time{}, errInput
		}
	}
	var start *time.Time
	end := now.UTC()
	if f.From != "" {
		day, err := time.Parse(time.DateOnly, f.From)
		if err != nil {
			return nil, end, errInput
		}
		start = &day
	}
	if f.To != "" {
		day, err := time.Parse(time.DateOnly, f.To)
		if err != nil || day.After(now.UTC()) {
			return nil, end, errInput
		}
		end = day.AddDate(0, 0, 1)
		if end.After(now) {
			end = now.UTC()
		}
	}
	if start != nil && !start.Before(end) {
		return nil, end, errInput
	}
	return start, end, nil
}

type stageSummary struct {
	Plans           map[string]int `json:"plans"`
	Tasks           int            `json:"tasks"`
	Weight          int64          `json:"weight"`
	CompletedWeight int64          `json:"completed_weight"`
	Progress        *float64       `json:"progress"`
	OverdueTasks    int            `json:"overdue_tasks"`
	OverdueStages   int            `json:"overdue_stages"`
}
type employeeRow struct {
	DepartmentName    *string      `json:"department_name"`
	PositionName      *string      `json:"position_name"`
	ID                string       `json:"employee_id"`
	Name              string       `json:"name"`
	Department        *string      `json:"department_id"`
	Position          *string      `json:"position_id"`
	DimensionKnown    bool         `json:"dimension_known"`
	Profile           *string      `json:"profile_id"`
	ProfileVersion    *int64       `json:"profile_version"`
	GoalProfile       *string      `json:"goal_profile_id"`
	GoalVersion       *int64       `json:"goal_version"`
	Development       stageSummary `json:"development"`
	Adaptation        stageSummary `json:"adaptation"`
	Gap               int          `json:"gap"`
	Unassessed        int          `json:"unassessed"`
	RequirementsKnown bool         `json:"requirements_known"`
	Reserve           int          `json:"reserve_memberships"`
}

type sourceStatus struct {
	Name     string     `json:"source"`
	Seeded   *time.Time `json:"seeded_at"`
	Observed time.Time  `json:"observed_at"`
}
type historyEntry struct {
	Employee string          `json:"employee_id"`
	Kind     string          `json:"kind"`
	At       time.Time       `json:"occurred_at"`
	Version  int64           `json:"revision"`
	Payload  json.RawMessage `json:"payload"`
}
type planDetail struct {
	ID         string  `json:"plan_id"`
	Status     string  `json:"status"`
	Adaptation bool    `json:"adaptation"`
	Stages     []stage `json:"stages"`
}

type overview struct {
	PlanDetails         []planDetail   `json:"plan_details"`
	Filters             filters        `json:"filters"`
	AsOf                time.Time      `json:"as_of"`
	Updated             *time.Time     `json:"updated_at"`
	Sources             []sourceStatus `json:"sources"`
	Partial             bool           `json:"partial"`
	UnknownOrganization int            `json:"unknown_organization"`
	UnknownRequirements int            `json:"unknown_requirements"`
	Unassessed          int            `json:"unassessed"`
	Gap                 int            `json:"gap"`
	Reserve             int            `json:"reserve_memberships"`
	Development         stageSummary   `json:"development"`
	Adaptation          stageSummary   `json:"adaptation"`
	Employees           []employeeRow  `json:"employees"`
	History             []historyEntry `json:"history"`
	HistoryTruncated    bool           `json:"history_truncated"`
}

func newSummary() stageSummary {
	return stageSummary{Plans: map[string]int{"draft": 0, "active": 0, "completed": 0, "cancelled": 0}}
}

func (s *stageSummary) append(plan signalPayload, at time.Time) {
	s.Plans[plan.Status]++
	if plan.Status == "draft" || plan.Status == "cancelled" {
		return
	}
	for _, stage := range plan.Stages {
		complete := len(stage.Tasks) > 0
		for _, task := range stage.Tasks {
			s.Tasks++
			s.Weight += int64(task.Weight)
			if task.Status == "completed" {
				s.CompletedWeight += int64(task.Weight)
			} else {
				complete = false
				if plan.Status == "active" && task.Due != nil && !at.Before(*task.Due) {
					s.OverdueTasks++
				}
			}
		}
		if plan.Status == "active" && !complete && stage.Due != nil && !at.Before(*stage.Due) {
			s.OverdueStages++
		}
	}
}

func (s *stageSummary) finish() {
	if s.Weight > 0 {
		value := 100 * float64(s.CompletedWeight) / float64(s.Weight)
		s.Progress = &value
	}
}

func (a *app) overview(ctx context.Context, allowed access, f filters, at time.Time) (overview, error) {
	start, end, err := f.bounds(at)
	result := overview{Filters: f, AsOf: end, PlanDetails: []planDetail{}, Employees: []employeeRow{}, Sources: []sourceStatus{}, History: []historyEntry{},
		Development: newSummary(), Adaptation: newSummary()}
	if err != nil {
		return result, err
	}
	ids := make([]string, 0, len(allowed.Employees))
	names := make(map[string]string, len(allowed.Employees))
	for _, p := range allowed.Employees {
		if f.Employee == "" || f.Employee == p.ID {
			ids = append(ids, p.ID)
			names[p.ID] = p.Name
		}
	}
	if f.Employee != "" && len(ids) == 0 {
		return result, errForbidden
	}
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	if err = sourceState(ctx, tx, &result); err != nil {
		return result, err
	}
	if a.streamReady != nil && !a.streamReady(ctx) {
		result.Partial = true
	}
	people, err := tx.Query(ctx, `SELECT e.id,p.payload->>'department_id',p.payload->>'position_id',p.payload IS NOT NULL,
 (SELECT payload->>'name' FROM analytics_facts WHERE kind='department' AND object_key=p.payload->>'department_id'
 AND occurred_at<$2 ORDER BY revision DESC LIMIT 1),p.payload->>'position',
 p.payload->>'position_profile_id',requirements.revision,goal.payload->>'profile_id',
 coalesce((goal.payload->>'profile_version')::bigint,(goal.payload->>'version')::bigint),metrics.gap,metrics.unassessed,
 (SELECT count(*) FROM (SELECT DISTINCT ON(object_key) payload FROM analytics_facts
 WHERE kind='reserve' AND employee_id=e.id AND occurred_at < $2 ORDER BY object_key,revision DESC) r WHERE (payload->>'included')::boolean)
 FROM unnest($1::uuid[]) e(id)
 LEFT JOIN LATERAL(SELECT payload FROM analytics_facts WHERE kind='person' AND object_key=e.id::text AND occurred_at < $2 ORDER BY revision DESC LIMIT 1)p ON true
 LEFT JOIN LATERAL(SELECT revision,payload FROM analytics_facts WHERE kind='profile' AND object_key=p.payload->>'position_profile_id' AND occurred_at < $2 ORDER BY revision DESC LIMIT 1) requirements ON true
 LEFT JOIN LATERAL(SELECT payload FROM analytics_facts WHERE kind='goal' AND object_key=e.id::text AND occurred_at < $2 ORDER BY revision DESC LIMIT 1) goal ON true
 CROSS JOIN LATERAL(SELECT count(*) FILTER(WHERE final.payload IS NULL) unassessed,
 count(*) FILTER(WHERE (final.payload->>'level')::int < (req->>'level')::int) gap
 FROM jsonb_array_elements(requirements.payload->'requirements') req
 LEFT JOIN LATERAL(SELECT payload FROM analytics_facts WHERE kind='final' AND object_key=e.id::text||':'||(req->>'competency_id')
 AND occurred_at<$2 ORDER BY revision DESC LIMIT 1) final ON true) metrics
 ORDER BY e.id`, ids, end)
	if err != nil {
		return result, err
	}
	index := map[string]int{}
	for people.Next() {
		row := employeeRow{Development: newSummary(), Adaptation: newSummary()}
		if err = people.Scan(&row.ID, &row.Department, &row.Position, &row.DimensionKnown, &row.DepartmentName, &row.PositionName, &row.Profile, &row.ProfileVersion,
			&row.GoalProfile, &row.GoalVersion, &row.Gap, &row.Unassessed, &row.Reserve); err != nil {
			people.Close()
			return result, err
		}
		if !row.DimensionKnown {
			result.UnknownOrganization++
		}
		if f.Department != "" && (row.Department == nil || *row.Department != f.Department) ||
			f.Position != "" && (row.Position == nil || *row.Position != f.Position) {
			continue
		}
		row.Name = names[row.ID]
		row.RequirementsKnown = row.ProfileVersion != nil
		if !row.RequirementsKnown {
			result.UnknownRequirements++
		}
		result.Gap += row.Gap
		result.Unassessed += row.Unassessed
		result.Reserve += row.Reserve
		index[row.ID] = len(result.Employees)
		result.Employees = append(result.Employees, row)
	}
	people.Close()
	if err = people.Err(); err != nil {
		return result, err
	}
	selected := make([]string, 0, len(result.Employees))
	for _, row := range result.Employees {
		selected = append(selected, row.ID)
	}
	plans, err := tx.Query(ctx, `SELECT object_key,employee_id::text,payload FROM (
 SELECT DISTINCT ON(object_key) object_key,employee_id,payload FROM analytics_facts
 WHERE kind='plan' AND employee_id=ANY($1::uuid[]) AND occurred_at<$2 ORDER BY object_key,revision DESC
 ) current WHERE $3::timestamptz IS NULL OR EXISTS(SELECT 1 FROM analytics_facts h WHERE h.kind='plan' AND h.object_key=current.object_key AND h.occurred_at>=$3 AND h.occurred_at<$2)`, selected, end, start)
	if err != nil {
		return result, err
	}
	for plans.Next() {
		var planID, employee string
		var snapshot signalPayload
		if err = plans.Scan(&planID, &employee, &snapshot); err != nil {
			plans.Close()
			return result, err
		}
		if f.Employee != "" {
			result.PlanDetails = append(result.PlanDetails, planDetail{ID: planID, Status: snapshot.Status, Adaptation: *snapshot.Adaptation, Stages: snapshot.Stages})
		}
		row := &result.Employees[index[employee]]
		if *snapshot.Adaptation {
			row.Adaptation.append(snapshot, end)
			result.Adaptation.append(snapshot, end)
		} else {
			row.Development.append(snapshot, end)
			result.Development.append(snapshot, end)
		}
	}
	plans.Close()
	if err = plans.Err(); err != nil {
		return result, err
	}
	for i := range result.Employees {
		result.Employees[i].Development.finish()
		result.Employees[i].Adaptation.finish()
	}
	result.Development.finish()
	result.Adaptation.finish()
	slices.SortFunc(result.Employees, func(a, b employeeRow) int {
		if a.Name < b.Name {
			return -1
		}
		if a.Name > b.Name {
			return 1
		}
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	if err = appendHistory(ctx, tx, &result, selected, start, end); err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

func sourceState(ctx context.Context, tx pgx.Tx, result *overview) error {
	rows, err := tx.Query(ctx, "SELECT source,seeded_at,observed_at FROM analytics_sources ORDER BY source")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var status sourceStatus
		if err = rows.Scan(&status.Name, &status.Seeded, &status.Observed); err != nil {
			return err
		}
		if result.Updated == nil || status.Observed.After(*result.Updated) {
			at := status.Observed
			result.Updated = &at
		}
		if status.Seeded == nil {
			result.Partial = true
		}
		result.Sources = append(result.Sources, status)
	}
	result.Partial = result.Partial || len(result.Sources) != 3
	return rows.Err()
}

func appendHistory(ctx context.Context, tx pgx.Tx, result *overview, ids []string, start *time.Time, end time.Time) error {
	rows, err := tx.Query(ctx, `SELECT employee_id::text,kind,occurred_at,revision,payload
 FROM analytics_facts WHERE kind IN ('final','reserve','goal') AND employee_id=ANY($1::uuid[]) AND occurred_at<$2
 AND ($3::timestamptz IS NULL OR occurred_at>=$3) ORDER BY occurred_at DESC,kind,object_key,revision LIMIT 501`, ids, end, start)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if len(result.History) == 500 {
			result.HistoryTruncated = true
			break
		}
		var fact historyEntry
		if err = rows.Scan(&fact.Employee, &fact.Kind, &fact.At, &fact.Version, &fact.Payload); err != nil {
			return err
		}
		result.History = append(result.History, fact)
	}
	return rows.Err()
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, code := 503, "UNAVAILABLE"
	switch {
	case errors.Is(err, errForbidden):
		status, code = 403, "FORBIDDEN"
	case errors.Is(err, errUnauthorized):
		status, code = 401, "UNAUTHORIZED"
	case errors.Is(err, errInput):
		status, code = 400, "INVALID_INPUT"
	case errors.Is(err, pgx.ErrNoRows):
		status, code = 404, "NOT_FOUND"
	}
	writeJSON(w, status, map[string]string{"code": code, "message": http.StatusText(status), "correlation_id": r.Header.Get("X-Request-ID")})
}

func (a *app) readOverview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	scope, err := a.scope(ctx, r, "")
	if err != nil {
		problem(w, r, err)
		return
	}
	q := r.URL.Query()
	f := filters{Department: q.Get("department_id"), Position: q.Get("position_id"), Employee: q.Get("employee_id"), From: q.Get("from"), To: q.Get("to")}
	result, err := a.overview(ctx, scope, f, time.Now())
	if err != nil {
		problem(w, r, err)
		return
	}
	writeJSON(w, 200, result)
}
