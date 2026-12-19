package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
	"idp-platform/development-plan/internal/domain"
	"idp-platform/kafkaconsumer"
)

type adaptationTemplateCommand struct {
	Position   string                    `json:"position_id"`
	Department *string                   `json:"department_id"`
	Expected   int64                     `json:"expected_version"`
	Active     bool                      `json:"active"`
	Content    domain.AdaptationTemplate `json:"content"`
}

func (a *app) registerAdaptation(mux *http.ServeMux, api string) {
	mux.HandleFunc("GET "+api+"/adaptation/templates", a.protected(true, a.adaptationTemplates))
	mux.HandleFunc("POST "+api+"/adaptation/templates", a.protected(true, a.saveAdaptationTemplate))
	mux.HandleFunc("PUT "+api+"/adaptation/templates/{id}", a.protected(true, a.saveAdaptationTemplate))
	mux.HandleFunc("GET "+api+"/adaptation/templates/{id}/versions", a.protected(true, a.adaptationVersions))
	mux.HandleFunc("GET "+api+"/adaptation/hires", a.protected(true, a.adaptationHires))
	mux.HandleFunc("POST "+api+"/adaptation/hires/{id}/retry", a.protected(true, a.retryAdaptation))
}

func (a *app) adaptationList(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	var data json.RawMessage
	if err := a.db.QueryRow(r.Context(), query, args...).Scan(&data); err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *app) adaptationTemplates(w http.ResponseWriter, r *http.Request, _ access) {
	a.adaptationList(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(rows) ORDER BY active DESC,id),'[]') FROM (
 SELECT t.*,v.content FROM adaptation_templates t JOIN adaptation_template_versions v ON v.template_id=t.id AND v.version=t.version
 ORDER BY t.active DESC,t.id LIMIT 200) rows`)
}

func (a *app) adaptationVersions(w http.ResponseWriter, r *http.Request, _ access) {
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	a.adaptationList(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(rows) ORDER BY version DESC),'[]') FROM (
 SELECT * FROM adaptation_template_versions WHERE template_id=$1 ORDER BY version DESC LIMIT 100) rows`, id)
}

func (a *app) adaptationHires(w http.ResponseWriter, r *http.Request, _ access) {
	a.adaptationList(w, r, `SELECT coalesce(jsonb_agg(to_jsonb(rows) ORDER BY hired_at DESC,hire_id),'[]') FROM (
 SELECT h.*,p.id AS plan_id FROM adaptation_hires h LEFT JOIN plans p USING(hire_id)
 ORDER BY h.hired_at DESC,h.hire_id LIMIT 200) rows`)
}

func (a *app) saveAdaptationTemplate(w http.ResponseWriter, r *http.Request, actor access) {
	var c adaptationTemplateCommand
	if !input(w, r, &c) {
		return
	}
	id := r.PathValue("id")
	if !uuid(c.Position) || c.Department != nil && !uuid(*c.Department) || id != "" && (!uuid(id) || c.Expected < 1) {
		problem(w, r, errInput)
		return
	}
	sample, err := c.Content.Instantiate(time.Now(), os.Getenv("ORGANIZATION_TIMEZONE"))
	if err == nil {
		for _, stage := range sample.Stages {
			for _, task := range stage.Tasks {
				for _, link := range task.Links {
					if !validLink(link) {
						err = errInput
					}
				}
			}
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	ctx := r.Context()
	query := "/internal/v1/development/adaptation-target?position_id=" + c.Position
	if c.Department != nil {
		query += "&department_id=" + *c.Department
	}
	response, err := a.employeeRequest(ctx, "GET", query, nil, "", "")
	if err != nil {
		problem(w, r, err)
		return
	}
	response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		problem(w, r, errInput)
		return
	}
	if response.StatusCode != http.StatusOK {
		problem(w, r, errors.New("Employee catalog unavailable"))
		return
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var version int64
	if id == "" {
		err = tx.QueryRow(ctx, "INSERT INTO adaptation_templates(position_id,department_id,active,author_id) VALUES($1,$2,$3,$4) RETURNING id::text,version",
			c.Position, c.Department, c.Active, actor.ActorID).Scan(&id, &version)
	} else {
		err = tx.QueryRow(ctx, `UPDATE adaptation_templates SET active=$4,version=version+1
 WHERE id=$1 AND position_id=$2 AND department_id IS NOT DISTINCT FROM $3::uuid AND version=$5 RETURNING version`,
			id, c.Position, c.Department, c.Active, c.Expected).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			err = errConflict
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO adaptation_template_versions(template_id,version,content,author_id) VALUES($1,$2,$3,$4)", id, version, c.Content, actor.ActorID)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"id": id, "version": version})
}

type hireSnapshot struct {
	Hire       string  `json:"hire_id"`
	Employee   string  `json:"employee_id"`
	Position   *string `json:"position_id"`
	Department *string `json:"department_id"`
	Manager    *string `json:"manager_id"`
	Active     bool    `json:"active"`
}

func (a *app) currentHire(ctx context.Context, employee string) (hireSnapshot, error) {
	var hire hireSnapshot
	resp, err := a.employeeRequest(ctx, "GET", "/internal/v1/development/hire/"+employee, nil, "", "")
	if err != nil {
		return hire, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return hire, nil
	}
	if resp.StatusCode != http.StatusOK {
		return hire, errors.New("Employee hire unavailable")
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&hire)
	if err == nil && (hire.Employee != employee || !uuid(hire.Hire)) {
		err = errors.New("invalid Employee hire snapshot")
	}
	return hire, err
}

func (a *app) applyHire(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	event, err := readEnvelope(message)
	if err != nil {
		return kafkaconsumer.ErrInvalid
	}
	if event.Type != "employee.hired.v1" {
		return kafkaconsumer.CheckVersion(event.Type, "employee.hired.v1")
	}
	var hire hireSnapshot
	if json.Unmarshal(event.Payload, &hire) != nil || hire.Employee != event.Aggregate || !uuid(hire.Hire) ||
		hire.Position != nil && !uuid(*hire.Position) || hire.Department != nil && !uuid(*hire.Department) {
		return kafkaconsumer.ErrInvalid
	}
	return consumeOnce(ctx, tx, event, func(ctx context.Context, tx pgx.Tx, event envelope) error {
		result, err := tx.Exec(ctx, `INSERT INTO adaptation_hires(hire_id,employee_id,position_id,department_id,hired_at,state)
 VALUES($1,$2,$3,$4,$5,'no_template') ON CONFLICT DO NOTHING`, hire.Hire, hire.Employee, hire.Position, hire.Department, event.OccurredAt)
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
		if err != nil {
			return err
		}
		r.Header.Set("X-Request-ID", event.CorrelationID)
		_, err = a.assignAdaptation(r, tx, hire.Hire, false)
		return err
	})
}

func (a *app) retryAdaptation(w http.ResponseWriter, r *http.Request, _ access) {
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	state, err := a.assignAdaptation(r, tx, id, true)
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]string{"state": state})
}

func (a *app) assignAdaptation(r *http.Request, tx pgx.Tx, id string, retry bool) (string, error) {
	ctx := r.Context()
	var employee, state string
	var position, department *string
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT employee_id::text,position_id::text,department_id::text,hired_at,state
 FROM adaptation_hires WHERE hire_id=$1 FOR UPDATE`, id).Scan(&employee, &position, &department, &at, &state)
	if err != nil || state == "assigned" {
		return state, err
	}
	current, err := a.currentHire(ctx, employee)
	if err != nil {
		return "", err
	}
	if current.Hire != id || !current.Active {
		return "inactive", markHire(ctx, tx, id, "inactive", position, department)
	}
	if retry || position == nil {
		position, department = current.Position, current.Department
	}
	var source, author string
	var version int64
	var template domain.AdaptationTemplate
	err = tx.QueryRow(ctx, `SELECT t.id::text,t.author_id::text,t.version,v.content FROM adaptation_templates t
 JOIN adaptation_template_versions v ON v.template_id=t.id AND v.version=t.version
 WHERE t.position_id=$1 AND t.active AND (t.department_id IS NULL OR t.department_id=$2)
 ORDER BY (t.department_id IS NOT NULL) DESC LIMIT 1`, position, department).Scan(&source, &author, &version, &template)
	if errors.Is(err, pgx.ErrNoRows) {
		if err = markHire(ctx, tx, id, "no_template", position, department); err != nil {
			return "", err
		}
		tag, err := tx.Exec(ctx, "UPDATE adaptation_hires SET no_template_notified=true WHERE hire_id=$1 AND NOT no_template_notified", id)
		if err == nil && tag.RowsAffected() == 1 {
			err = enqueue(ctx, tx, r, "development.adaptation_template_missing.v1", id, 1,
				map[string]string{"hire_id": id, "employee_id": employee})
		}
		return "no_template", err
	}
	if err != nil {
		return "", err
	}
	content, err := template.Instantiate(at, os.Getenv("ORGANIZATION_TIMEZONE"))
	if err != nil {
		return "", err
	}
	var idErr error
	content, err = domain.Prepare(content, nil, func() string {
		if idErr != nil {
			return ""
		}
		value, e := idFromDB(ctx, tx)
		idErr = e
		return value
	})
	if idErr != nil {
		return "", idErr
	}
	if err != nil {
		return "", err
	}
	p := plan{Employee: employee, Author: author, Status: "active", Revision: 1, Hire: &id, AdaptationTemplate: &source, AdaptationVersion: &version, Content: content}
	err = tx.QueryRow(ctx, `INSERT INTO plans(employee_id,author_id,status,hire_id,adaptation_template_id,adaptation_template_version,content)
 VALUES($1,$2,'active',$3,$4,$5,$6) RETURNING id::text`, employee, author, id, source, version, content).Scan(&p.ID)
	if err != nil {
		return "", err
	}
	commandID, err := idFromDB(ctx, tx)
	if err != nil {
		return "", err
	}
	if err = a.record(ctx, tx, r, &p, command{ID: commandID, Action: "assign", Reason: "Назначение по факту приёма"}, nil, author, commandID); err != nil {
		return "", err
	}
	return "assigned", markHire(ctx, tx, id, "assigned", position, department)
}

func markHire(ctx context.Context, tx pgx.Tx, id, state string, position, department *string) error {
	_, err := tx.Exec(ctx, `UPDATE adaptation_hires SET state=$2,position_id=$3,department_id=$4,examined_at=clock_timestamp() WHERE hire_id=$1`, id, state, position, department)
	return err
}
