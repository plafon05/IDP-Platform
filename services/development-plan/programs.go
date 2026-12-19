package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"idp-platform/development-plan/internal/domain"
)

type program struct {
	ID               string         `json:"id"`
	Author           string         `json:"author_id"`
	Version          int64          `json:"version"`
	Published        bool           `json:"published"`
	PublishedVersion *int64         `json:"published_version"`
	Archived         bool           `json:"archived"`
	Content          domain.Content `json:"content"`
}

func (a *app) programs(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsManager && !actor.CatalogAdmin {
		problem(w, r, errForbidden)
		return
	}
	a.programList(w, r, actor, false)
}

func (a *app) programList(w http.ResponseWriter, r *http.Request, actor access, publicOnly bool) {
	rows, err := a.db.Query(r.Context(), `SELECT p.id::text,p.author_id::text,p.version,p.published,p.archived,p.published_version,
 CASE WHEN p.author_id=$1 AND $2 THEN p.content ELSE v.content END AS visible_content
 FROM programs p LEFT JOIN program_versions v ON v.program_id=p.id AND v.version=p.published_version
 WHERE (p.author_id=$1 AND $2) OR (p.published AND NOT p.archived) ORDER BY (CASE WHEN p.author_id=$1 AND $2 THEN p.content ELSE v.content END)->>'title',p.id`, actor.ActorID, actor.IsManager && !publicOnly)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	result := []program{}
	q := strings.ToLower(r.URL.Query().Get("q"))
	if len(q) > 200 {
		problem(w, r, errInput)
		return
	}
	for rows.Next() {
		var p program
		var data []byte
		if err = rows.Scan(&p.ID, &p.Author, &p.Version, &p.Published, &p.Archived, &p.PublishedVersion, &data); err == nil {
			err = json.Unmarshal(data, &p.Content)
		}
		if err != nil {
			problem(w, r, err)
			return
		}
		if q != "" && !strings.Contains(strings.ToLower(p.Content.Title+" "+p.Content.Theme), q) {
			continue
		}
		if profile := r.URL.Query().Get("profile_id"); profile != "" && !contains(p.Content.ProfileIDs, profile) {
			continue
		}
		if competency := r.URL.Query().Get("competency_id"); competency != "" && !contains(p.Content.CompetencyIDs, competency) {
			continue
		}
		if publicOnly {
			p.Author = ""
			p.Content = domain.Content{Title: p.Content.Title, CompetencyIDs: p.Content.CompetencyIDs, Stages: recommendableStages(p.Content.Stages)}
		}
		result = append(result, p)
	}
	if rows.Err() != nil {
		problem(w, r, rows.Err())
		return
	}
	respond(w, 200, result)
}
func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func (p program) ownedByManager(actor access) bool {
	return actor.IsManager && p.Author == actor.ActorID
}

func (p program) canRead(actor access) bool {
	return p.ownedByManager(actor) || (actor.IsManager || actor.CatalogAdmin) && p.Published && !p.Archived
}

func (p program) canRun(actor access, action string) bool {
	switch action {
	case "", "edit", "publish":
		return p.ownedByManager(actor)
	case "unpublish", "archive":
		return p.ownedByManager(actor) || actor.CatalogAdmin && p.Published && !p.Archived
	default:
		return false
	}
}

func (a *app) saveProgram(w http.ResponseWriter, r *http.Request, actor access) {
	var c command
	if !input(w, r, &c) {
		return
	}
	if !uuid(c.ID) || len(c.Reason) > 10000 || c.Version != nil && (c.Action != "publish" || *c.Version < 1) {
		problem(w, r, errInput)
		return
	}
	switch c.Action {
	case "", "edit", "publish", "unpublish", "archive":
	default:
		problem(w, r, errInput)
		return
	}
	if !actor.IsManager && !actor.CatalogAdmin {
		problem(w, r, errForbidden)
		return
	}
	tx, err := a.db.Begin(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(r.Context())
	var p program
	var data []byte
	id := r.PathValue("id")
	if id == "" && c.Action != "" && c.Action != "edit" {
		problem(w, r, errInput)
		return
	}
	if id == "" {
		if !actor.IsManager {
			problem(w, r, errForbidden)
			return
		}
		if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", c.ID); err != nil {
			problem(w, r, err)
			return
		}
		err = tx.QueryRow(r.Context(), "SELECT id::text FROM programs WHERE creation_id=$1 AND author_id=$2", c.ID, actor.ActorID).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			id = ""
			err = nil
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if id != "" {
		err = tx.QueryRow(r.Context(), "SELECT id::text,author_id::text,version,published,archived,published_version,content FROM programs WHERE id=$1 FOR UPDATE", id).Scan(&p.ID, &p.Author, &p.Version, &p.Published, &p.Archived, &p.PublishedVersion, &data)
		if err == nil {
			err = json.Unmarshal(data, &p.Content)
		}
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	// A request may have waited for a concurrent program command.
	actor, err = a.scope(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	if id == "" && !actor.IsManager || id != "" && !p.canRun(actor, c.Action) {
		problem(w, r, errForbidden)
		return
	}
	encoded, _ := json.Marshal(c)
	sum := sha256.Sum256(encoded)
	hash := hex.EncodeToString(sum[:])
	var previousHash string
	var previousActor *string
	var response json.RawMessage
	if id != "" {
		err = tx.QueryRow(r.Context(), "SELECT fingerprint,response,actor_id::text FROM program_commands WHERE program_id=$1 AND command_id=$2", id, c.ID).Scan(&previousHash, &response, &previousActor)
		if err == nil {
			if previousHash != hash || previousActor != nil && *previousActor != actor.ActorID {
				problem(w, r, errConflict)
				return
			}
			respond(w, 200, response)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			problem(w, r, err)
			return
		}
		err = nil
		if c.Expected != p.Version || p.Archived {
			problem(w, r, errConflict)
			return
		}
	}
	var publicContent domain.Content
	if p.Published && !p.ownedByManager(actor) {
		err = tx.QueryRow(r.Context(), "SELECT content FROM program_versions WHERE program_id=$1 AND version=$2", p.ID, p.PublishedVersion).Scan(&publicContent)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	var publishedSnapshot bool
	switch c.Action {
	case "", "edit":
		if err = domain.Validate(c.Content, false); err != nil {
			problem(w, r, errInput)
			return
		}
		for _, v := range append(append([]string{}, c.Content.ProfileIDs...), c.Content.CompetencyIDs...) {
			if !uuid(v) {
				problem(w, r, errInput)
				return
			}
		}
		if err = a.validateMaterials(r.Context(), tx, p.ID, c.Content); err != nil {
			problem(w, r, err)
			return
		}
		if err = validateTestVersions(r.Context(), tx, c.Content, &p.Content, actor.ActorID); err != nil {
			problem(w, r, err)
			return
		}
		var idErr error
		p.Content, err = domain.Prepare(c.Content, nil, func() string {
			value, e := idFromDB(r.Context(), tx)
			if e != nil {
				idErr = e
			}
			return value
		})
		if err == nil {
			err = idErr
		}
	case "publish":
		p.Published = true
		if c.Version == nil {
			// Legacy callers publish the current content as a new revision.
			next := p.Version + 1
			p.PublishedVersion = &next
			publishedSnapshot = true
		} else {
			tag, updateErr := tx.Exec(r.Context(), "UPDATE program_versions SET published=true WHERE program_id=$1 AND version=$2", p.ID, *c.Version)
			err = updateErr
			if err == nil && tag.RowsAffected() != 1 {
				err = pgx.ErrNoRows
			}
			p.PublishedVersion = c.Version
		}
	case "unpublish", "archive":
		p.Published = false
		p.PublishedVersion = nil
		p.Archived = c.Action == "archive"
	default:
		err = errInput
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if p.ID == "" {
		p.Author = actor.ActorID
		p.Version = 1
		body, _ := json.Marshal(p.Content)
		err = tx.QueryRow(r.Context(), "INSERT INTO programs(author_id,content,creation_id) VALUES($1,$2,$3) RETURNING id::text", p.Author, body, c.ID).Scan(&p.ID)
	} else {
		p.Version++
		body, _ := json.Marshal(p.Content)
		_, err = tx.Exec(r.Context(), "UPDATE programs SET version=$2,published=$3,archived=$4,content=$5,published_version=$6 WHERE id=$1", p.ID, p.Version, p.Published, p.Archived, body, p.PublishedVersion)
	}
	if err == nil {
		body, _ := json.Marshal(p.Content)
		_, err = tx.Exec(r.Context(), "INSERT INTO program_versions(program_id,version,author_id,reason,content,published) VALUES($1,$2,$3,$4,$5,$6)", p.ID, p.Version, actor.ActorID, c.Reason, body, publishedSnapshot)
	}
	if !p.ownedByManager(actor) {
		p.Content = publicContent
	}
	if err == nil {
		body, _ := json.Marshal(p)
		_, err = tx.Exec(r.Context(), "INSERT INTO program_commands(program_id,command_id,fingerprint,response,actor_id) VALUES($1,$2,$3,$4,$5)", p.ID, c.ID, hash, body, actor.ActorID)
	}
	if err == nil {
		err = enqueue(r.Context(), tx, r, "development.program_updated.v1", p.ID, p.Version, map[string]any{"program_id": p.ID, "version": p.Version, "published": p.Published, "archived": p.Archived, "published_version": p.PublishedVersion})
	}
	if err == nil {
		err = tx.Commit(r.Context())
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, p)
}
func (a *app) programVersions(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsManager && !actor.CatalogAdmin {
		problem(w, r, errForbidden)
		return
	}
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE((
 SELECT jsonb_agg(to_jsonb(v) ORDER BY v.version) FROM program_versions v
 WHERE v.program_id=p.id AND ((p.author_id=$2 AND $3) OR v.published)), '[]')
 FROM programs p WHERE p.id=$1 AND ((p.author_id=$2 AND $3) OR (p.published AND NOT p.archived))`,
		r.PathValue("id"), actor.ActorID, actor.IsManager).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func recommendableStages(stages []domain.Stage) []domain.Stage {
	result := make([]domain.Stage, 0, len(stages))
	for _, stage := range stages {
		tasks := make([]domain.Task, 0, len(stage.Tasks))
		for _, task := range stage.Tasks {
			tasks = append(tasks, domain.Task{ID: task.ID, Title: task.Title, Competencies: task.Competencies})
		}
		result = append(result, domain.Stage{Tasks: tasks})
	}
	return result
}
