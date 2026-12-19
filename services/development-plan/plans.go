package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/development-plan/internal/domain"
)

type plan struct {
	Hire               *string         `json:"hire_id,omitempty"`
	AdaptationTemplate *string         `json:"adaptation_template_id,omitempty"`
	AdaptationVersion  *int64          `json:"adaptation_template_version,omitempty"`
	ID                 string          `json:"id"`
	Employee           string          `json:"employee_id"`
	Author             string          `json:"author_id"`
	Revision           int64           `json:"revision"`
	Status             string          `json:"status"`
	Shared             bool            `json:"shared"`
	Source             *string         `json:"source_program_id"`
	SourceVersion      *int64          `json:"source_version"`
	Basis              json.RawMessage `json:"basis"`
	Content            domain.Content  `json:"content"`
	Progress           *float64        `json:"progress"`
}
type command struct {
	ID          string         `json:"command_id"`
	Expected    int64          `json:"expected_revision"`
	Action      string         `json:"action"`
	Reason      string         `json:"reason"`
	Employee    string         `json:"employee_id"`
	Program     *string        `json:"program_id"`
	Version     *int64         `json:"program_version"`
	UseTalent   bool           `json:"use_talent_basis"`
	Content     domain.Content `json:"content"`
	Shared      bool           `json:"shared"`
	Task        string         `json:"task_id"`
	Result      string         `json:"result_id"`
	Body        string         `json:"body"`
	Attachments []string       `json:"attachments"`
	Approve     bool           `json:"approve"`
}
type queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func loadPlan(ctx context.Context, db queryer, id string, lock bool) (plan, error) {
	var p plan
	var content []byte
	q := "SELECT id::text,employee_id::text,author_id::text,revision,status,shared,source_program_id::text,source_version,basis,content,hire_id::text,adaptation_template_id::text,adaptation_template_version FROM plans WHERE id=$1"
	if lock {
		q += " FOR UPDATE"
	}
	err := db.QueryRow(ctx, q, id).Scan(&p.ID, &p.Employee, &p.Author, &p.Revision, &p.Status, &p.Shared, &p.Source, &p.SourceVersion, &p.Basis, &content, &p.Hire, &p.AdaptationTemplate, &p.AdaptationVersion)
	if err == nil {
		err = json.Unmarshal(content, &p.Content)
	}
	p.Progress = domain.Progress(p.Content)
	return p, err
}
func (a *app) planAccess(r *http.Request, p plan) (access, error) {
	r.SetPathValue("employee", p.Employee)
	allowed, err := a.scope(r)
	if err == nil && p.Status == "draft" && allowed.ActorID == p.Employee && !p.Shared {
		err = errForbidden
	}
	return allowed, err
}
func idFromDB(ctx context.Context, db queryer) (string, error) {
	var id string
	err := db.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id)
	return id, err
}
func (a *app) record(ctx context.Context, tx pgx.Tx, r *http.Request, p *plan, c command, task *domain.Task, actor, fingerprint string) error {
	if err := syncTestAssignments(r, tx, p, actor); err != nil {
		return err
	}
	if err := a.checkpoints(r, tx, p, actor); err != nil {
		return err
	}
	if err := syncReminders(ctx, tx, p); err != nil {
		return err
	}
	p.Progress = domain.Progress(p.Content)
	body, err := json.Marshal(p.Content)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE plans SET revision=$2,status=$3,shared=$4,content=$5 WHERE id=$1", p.ID, p.Revision, p.Status, p.Shared, body)
	if err != nil {
		return err
	}
	snapshot, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var recorded time.Time
	err = tx.QueryRow(ctx, "INSERT INTO plan_revisions(plan_id,revision,actor_id,action,reason,snapshot) VALUES($1,$2,$3,$4,$5,$6) RETURNING occurred_at", p.ID, p.Revision, actor, c.Action, c.Reason, snapshot).Scan(&recorded)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO plan_commands(plan_id,command_id,fingerprint,response) VALUES($1,$2,$3,$4)", p.ID, c.ID, fingerprint, snapshot)
	if err != nil {
		return err
	}
	if err = enqueue(ctx, tx, r, "development.plan_fact.v1", p.ID, p.Revision, factOf(*p, recorded)); err != nil {
		return err
	}
	payload := map[string]any{"plan_id": p.ID, "employee_id": p.Employee, "status": p.Status, "progress": p.Progress, "revision": p.Revision, "action": c.Action}
	if task != nil && task.ResultID != "" && (c.Action == "submit" || c.Action == "review") {
		payload["task_id"] = task.ID
		payload["task_status"] = task.Status
		payload["result_id"] = task.ResultID
	}
	if p.Hire != nil {
		payload["adaptation_id"], payload["hire_id"] = p.ID, *p.Hire
		payload["template_id"], payload["template_version"] = p.AdaptationTemplate, p.AdaptationVersion
		kind := "updated"
		switch c.Action {
		case "assign":
			kind = "assigned"
		case "complete":
			kind = "completed"
		case "cancel":
			kind = "cancelled"
		}
		return enqueue(ctx, tx, r, "development.adaptation_"+kind+".v1", p.ID, p.Revision, payload)
	}
	return enqueue(ctx, tx, r, "development.plan_updated.v1", p.ID, p.Revision, payload)
}
func (a *app) createPlan(w http.ResponseWriter, r *http.Request, _ access) {
	var c command
	if !input(w, r, &c) {
		return
	}
	c.Action = "create"
	original, _ := json.Marshal(c)
	originalSum := sha256.Sum256(original)
	fingerprint := hex.EncodeToString(originalSum[:])
	if !uuid(c.ID) || !uuid(c.Employee) || (c.Program == nil) != (c.Version == nil) || c.Version != nil && *c.Version < 1 {
		problem(w, r, errInput)
		return
	}
	r.SetPathValue("employee", c.Employee)
	allowed, err := a.scope(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	if !allowed.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	// A stable command ID also makes creation safe to repeat.
	if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", c.ID); err != nil {
		problem(w, r, err)
		return
	}
	var prior []byte
	var priorHash string
	err = tx.QueryRow(r.Context(), "SELECT response,fingerprint FROM plan_commands WHERE command_id=$1 AND response->>'author_id'=$2", c.ID, allowed.ActorID).Scan(&prior, &priorHash)
	if err == nil {
		var p plan
		if err = json.Unmarshal(prior, &p); err != nil {
			problem(w, r, err)
			return
		}
		if priorHash != fingerprint || p.Employee != c.Employee {
			problem(w, r, errConflict)
			return
		}
		respond(w, 200, p)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		problem(w, r, err)
		return
	}
	if c.Program != nil {
		if !uuid(*c.Program) || c.Version == nil || *c.Version < 1 {
			problem(w, r, errInput)
			return
		}
		start, end := c.Content.Start, c.Content.End
		var data []byte
		err = tx.QueryRow(r.Context(), `SELECT v.content FROM programs p JOIN program_versions v ON v.program_id=p.id
 WHERE p.id=$1 AND v.version=$2 AND NOT p.archived AND (p.author_id=$3 OR (p.published AND v.published)) FOR SHARE OF p`, *c.Program, *c.Version, allowed.ActorID).Scan(&data)
		if err == nil {
			err = json.Unmarshal(data, &c.Content)
		}
		if err != nil {
			problem(w, r, err)
			return
		}
		c.Content.Start = start
		c.Content.End = end
	}
	c.Content, err = domain.ResolveDeadlines(c.Content, os.Getenv("ORGANIZATION_TIMEZONE"), false)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = domain.Validate(c.Content, true); err != nil {
		problem(w, r, errInput)
		return
	}
	if c.Program == nil {
		if err = validateTestVersions(r.Context(), tx, c.Content, nil, allowed.ActorID); err != nil {
			problem(w, r, err)
			return
		}
	}
	var idErr error
	content, err := domain.Prepare(c.Content, nil, func() string {
		id, e := idFromDB(r.Context(), tx)
		if e != nil {
			idErr = e
		}
		return id
	})
	if err == nil {
		err = idErr
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	p := plan{Employee: c.Employee, Author: allowed.ActorID, Revision: 1, Status: "draft", Source: c.Program, SourceVersion: c.Version, Content: content}
	p.Basis, err = a.talentBasis(r, c.Employee, allowed.Revision)
	if err != nil {
		problem(w, r, err)
		return
	}
	p.ID, err = idFromDB(r.Context(), tx)
	if err == nil {
		body, _ := json.Marshal(content)
		_, err = tx.Exec(r.Context(), "INSERT INTO plans(id,employee_id,author_id,status,source_program_id,source_version,basis,content) VALUES($1,$2,$3,'draft',$4,$5,$6,$7)", p.ID, p.Employee, p.Author, p.Source, p.SourceVersion, p.Basis, body)
	}

	if err == nil && p.Source != nil {
		err = a.copyMaterials(r.Context(), tx, &p, allowed.ActorID)
	}
	if err == nil {
		err = a.validateMaterials(r.Context(), tx, p.ID, p.Content)
	}
	if err == nil {
		err = a.record(r.Context(), tx, r, &p, c, nil, allowed.ActorID, fingerprint)
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 201, p)
}
func (a *app) getPlan(w http.ResponseWriter, r *http.Request, _ access) {
	p, err := loadPlan(r.Context(), a.db, r.PathValue("id"), false)
	var allowed access
	if err == nil {
		allowed, err = a.planAccess(r, p)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var comments, results, attachments json.RawMessage
	for _, item := range []struct {
		query string
		value *json.RawMessage
	}{
		{"SELECT COALESCE(jsonb_agg(to_jsonb(c) ORDER BY occurred_at,id),'[]') FROM plan_comments c WHERE plan_id=$1", &comments},
		{"SELECT COALESCE(jsonb_agg(to_jsonb(c)||jsonb_build_object('attachments',COALESCE(NULLIF(c.attachments,'null'::jsonb),'[]'::jsonb)) ORDER BY occurred_at,id),'[]') FROM task_results c WHERE plan_id=$1", &results},
		{"SELECT COALESCE(jsonb_agg(jsonb_build_object('id',id,'filename',filename,'size',size) ORDER BY created_at),'[]') FROM attachments WHERE plan_id=$1", &attachments},
	} {
		if err = a.db.QueryRow(r.Context(), item.query, p.ID).Scan(item.value); err != nil {
			problem(w, r, err)
			return
		}
	}
	respond(w, 200, map[string]any{"plan": p, "can_manage": allowed.CanAssess, "can_submit": allowed.CanSelf, "comments": comments, "results": results, "attachments": attachments})
}
func (a *app) listPlans(w http.ResponseWriter, r *http.Request, actor access) {
	query := r.URL.Query()
	page, limit := 1, 20
	var err error
	if value := query.Get("page_size"); value != "" {
		limit, err = strconv.Atoi(value)
	} else if value := query.Get("limit"); value != "" {
		limit, err = strconv.Atoi(value)
	}
	if err != nil || limit != 20 && limit != 50 && limit != 100 {
		problem(w, r, errInput)
		return
	}
	if value := query.Get("page"); value != "" {
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 || page > 1+(int(^uint(0)>>1)/limit) {
			problem(w, r, errInput)
			return
		}
	}
	offset := (page - 1) * limit
	if value := query.Get("offset"); value != "" {
		offset, err = strconv.Atoi(value)
		if err != nil || offset < 0 || query.Has("page") || query.Has("page_size") {
			problem(w, r, errInput)
			return
		}
		page = offset/limit + 1
	}
	q := r.URL.Query().Get("q")
	if err != nil || offset < 0 || len(q) > 200 {
		problem(w, r, errInput)
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope != "" && scope != "self" && scope != "team" {
		problem(w, r, errInput)
		return
	}
	if scope == "team" && !actor.IsManager {
		problem(w, r, errForbidden)
		return
	}
	resp, err := a.employeeRequest(r.Context(), "GET", "/internal/v1/development/targets?scope="+scope, nil, r.Header.Get("X-Actor-Assertion"), r.Header.Get("X-Request-ID"))
	if err != nil {
		problem(w, r, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		problem(w, r, errors.New("Employee targets unavailable"))
		return
	}
	var ids []string
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&ids); err != nil {
		problem(w, r, err)
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != "idp" && kind != "adaptation" {
		problem(w, r, errInput)
		return
	}
	var total int
	where := ` FROM plans WHERE employee_id=ANY($1::uuid[]) AND (employee_id<>$2 OR shared OR status<>'draft') AND content->>'title' ILIKE '%'||$3||'%'`
	if scope == "self" {
		where += " AND employee_id=$2"
	}
	if scope == "team" {
		where += " AND employee_id<>$2"
	}
	if kind == "adaptation" {
		where += " AND hire_id IS NOT NULL"
	} else {
		where += " AND hire_id IS NULL"
	}
	err = a.db.QueryRow(r.Context(), "SELECT count(*)"+where, ids, actor.ActorID, q).Scan(&total)
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, err := a.db.Query(r.Context(), "SELECT id::text"+where+" ORDER BY id LIMIT $4 OFFSET $5", ids, actor.ActorID, q, limit, offset)
	if err != nil {
		problem(w, r, err)
		return
	}
	planIDs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		problem(w, r, err)
		return
	}
	result := []plan{}
	for _, id := range planIDs {
		p, e := loadPlan(r.Context(), a.db, id, false)
		if e != nil {
			problem(w, r, e)
			return
		}
		result = append(result, p)
	}
	respond(w, 200, map[string]any{"items": result, "page": page, "page_size": limit, "total": total})
}
func (a *app) mutatePlan(w http.ResponseWriter, r *http.Request, _ access) {
	var c command
	if !input(w, r, &c) {
		return
	}
	if !uuid(c.ID) || c.Expected < 1 || len(c.Reason) > 10000 || len(c.Body) > 20000 || strings.ContainsRune(c.Reason+c.Body, 0) || c.Task != "" && !uuid(c.Task) || c.Result != "" && !uuid(c.Result) {
		problem(w, r, errInput)
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	p, err := loadPlan(r.Context(), tx, r.PathValue("id"), true)
	var allowed access
	if err == nil {
		allowed, err = a.planAccess(r, p)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	switch c.Action {
	case "edit", "share", "assign", "complete", "cancel", "review":
		if !allowed.CanAssess {
			problem(w, r, errForbidden)
			return
		}
	case "submit":
		if !allowed.CanSelf && !(p.Hire != nil && allowed.CanAssess) {
			problem(w, r, errForbidden)
			return
		}
	case "comment", "proposal":
		if !allowed.CanSelf && !allowed.CanAssess {
			problem(w, r, errForbidden)
			return
		}
	}
	fingerprint, _ := json.Marshal(c)
	hash := sha256.Sum256(fingerprint)
	var oldHash string
	var replay json.RawMessage
	err = tx.QueryRow(r.Context(), "SELECT fingerprint,response FROM plan_commands WHERE plan_id=$1 AND command_id=$2", p.ID, c.ID).Scan(&oldHash, &replay)
	if err == nil {
		if oldHash != hex.EncodeToString(hash[:]) {
			problem(w, r, errConflict)
			return
		}
		respond(w, 200, replay)
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		problem(w, r, err)
		return
	}
	err = nil
	if p.Revision != c.Expected {
		problem(w, r, errConflict)
		return
	}
	if p.Status == "completed" || p.Status == "cancelled" {
		problem(w, r, errConflict)
		return
	}
	manager := allowed.CanAssess
	var task *domain.Task
	for si := range p.Content.Stages {
		for ti := range p.Content.Stages[si].Tasks {
			t := &p.Content.Stages[si].Tasks[ti]
			if t.ID == c.Task {
				task = t
			}
		}
	}
	switch c.Action {
	case "edit":
		if !manager {
			err = errForbidden
			break
		}
		if p.Status == "active" && strings.TrimSpace(c.Reason) == "" {
			err = errInput
			break
		}
		c.Content, err = domain.ResolveDeadlines(c.Content, p.Content.TimeZone, p.Status == "active")
		if err != nil {
			break
		}
		if err = domain.Validate(c.Content, true); err != nil {
			err = errInput
			break
		}
		if p.Hire != nil {
			if err = domain.ValidateAdaptation(c.Content); err != nil {
				break
			}
		}
		if err = a.validateMaterials(r.Context(), tx, p.ID, c.Content); err != nil {
			break
		}
		if err = validateTestVersions(r.Context(), tx, c.Content, &p.Content, allowed.ActorID); err != nil {
			break
		}
		var idErr error
		p.Content, err = domain.Prepare(c.Content, &p.Content, func() string {
			id, e := idFromDB(r.Context(), tx)
			if e != nil {
				idErr = e
			}
			return id
		})
		if err == nil {
			err = idErr
		}
	case "share":
		if !manager || p.Status != "draft" {
			err = errForbidden
			break
		}
		p.Shared = c.Shared
	case "assign":
		if !manager || p.Status != "draft" {
			err = errForbidden
			break
		}
		p.Content, err = domain.ResolveDeadlines(p.Content, p.Content.TimeZone, true)
		if err != nil {
			break
		}
		p.Status = "active"
	case "complete":
		if !manager || p.Status != "active" {
			err = errForbidden
			break
		}
		p.Status = "completed"
	case "cancel":
		if !manager {
			err = errForbidden
			break
		}
		if strings.TrimSpace(c.Reason) == "" {
			err = errInput
			break
		}
		p.Status = "cancelled"
	case "submit":
		if p.Status != "active" || task == nil || task.Criterion != "employee_mark" ||
			task.Responsible == "manager" && !(p.Hire != nil && manager) || task.Responsible != "manager" && !allowed.CanSelf {
			err = errForbidden
			break
		}
		if task.Status == "completed" || task.Status == "on_review" {
			err = errConflict
			break
		}

		if err = a.validateAttachmentIDs(r.Context(), tx, p.ID, c.Attachments); err != nil {
			break
		}
		result, e := idFromDB(r.Context(), tx)
		err = e
		if err == nil {
			if c.Attachments == nil {
				c.Attachments = []string{}
			}
			files, _ := json.Marshal(c.Attachments)
			_, err = tx.Exec(r.Context(), "INSERT INTO task_results(id,plan_id,task_id,author_id,body,attachments) VALUES($1,$2,$3,$4,$5,$6)", result, p.ID, task.ID, allowed.ActorID, c.Body, files)
		}
		if err == nil {
			task.ResultID = result
			task.Status = domain.Completion(*task, domain.TaskResult{Source: "employee_mark", Completed: true})
		}
	case "review":
		if !manager || p.Status != "active" || task == nil {
			err = errForbidden
			break
		}
		if task.Status != "on_review" || task.ResultID != c.Result {
			err = errConflict
			break
		}
		if !c.Approve && strings.TrimSpace(c.Body) == "" {
			err = errInput
			break
		}
		task.Status = "completed"
		if !c.Approve {
			task.Status = "in_progress"
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO plan_comments(plan_id,task_id,author_id,kind,body) VALUES($1,$2,$3,'review',$4)", p.ID, task.ID, allowed.ActorID, c.Body)
	case "comment", "proposal":
		if strings.TrimSpace(c.Body) == "" || c.Task != "" && task == nil {
			err = errInput
			break
		}
		var taskID *string
		if c.Task != "" {
			taskID = &c.Task
		}
		_, err = tx.Exec(r.Context(), "INSERT INTO plan_comments(plan_id,task_id,author_id,kind,body) VALUES($1,$2,$3,$4,$5)", p.ID, taskID, allowed.ActorID, c.Action, c.Body)
	default:
		err = errInput
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	p.Revision++
	err = a.record(r.Context(), tx, r, &p, c, task, allowed.ActorID, hex.EncodeToString(hash[:]))
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, p)
}
func (a *app) history(w http.ResponseWriter, r *http.Request, _ access) {
	p, err := loadPlan(r.Context(), a.db, r.PathValue("id"), false)
	if err == nil {
		_, err = a.planAccess(r, p)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	var data json.RawMessage
	err = a.db.QueryRow(r.Context(), "SELECT COALESCE(jsonb_agg(to_jsonb(h) ORDER BY revision),'[]') FROM plan_revisions h WHERE plan_id=$1", p.ID).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}
