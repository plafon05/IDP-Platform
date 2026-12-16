package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	testform "idp-platform/talent/internal/domain/testing"
)

func (a *app) registerTesting(mux *http.ServeMux, api string) {
	mux.HandleFunc("GET "+api+"tests", a.protected(false, a.testLibrary))
	mux.HandleFunc("POST "+api+"tests", a.protected(false, a.saveTest))
	mux.HandleFunc("PUT "+api+"tests/{id}", a.protected(false, a.saveTest))
	mux.HandleFunc("GET "+api+"tests/{id}/versions", a.protected(false, a.testLibrary))
	const person = "people/{employee}/test-assignments"
	mux.HandleFunc("GET "+api+person, a.protected(false, a.listTestAssignments))
	mux.HandleFunc("POST "+api+person, a.protected(false, a.assignTest))
	mux.HandleFunc("GET "+api+person+"/{id}", a.protected(false, a.getTestAssignment))
	mux.HandleFunc("POST "+api+person+"/{id}/{action}", a.protected(false, a.runTest))
}

func (a *app) testLibrary(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsManager && !actor.CatalogAdmin {
		problem(w, r, errForbidden)
		return
	}
	var id *string
	if value := r.PathValue("id"); value != "" {
		if !uuid(value) {
			problem(w, r, errInput)
			return
		}
		id = &value
	}
	search := strings.TrimSpace(r.URL.Query().Get("q"))
	scope := r.URL.Query().Get("scope")
	if len(search) > 200 || strings.ContainsRune(search, 0) || scope != "" && scope != "archive" && scope != "library" {
		problem(w, r, errInput)
		return
	}
	var body json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT COALESCE(jsonb_agg(to_jsonb(items) ORDER BY title,id,version DESC),'[]') FROM (
 SELECT t.id::text,t.owner_id::text,t.revision,t.published,v.id::text AS test_version_id,v.version,v.title,v.form
 FROM test_templates t JOIN test_versions v ON v.template_id=t.id
 WHERE ($2::uuid IS NULL AND v.version=t.version OR $2=t.id)
 AND (t.owner_id=$1 OR t.published AND (v.version=t.version OR $4))
 AND ($3<>'archive' OR t.owner_id=$1) AND ($3<>'library' OR t.published)
 AND strpos(lower(v.title),lower($5))>0
 ORDER BY v.title,t.id,v.version DESC LIMIT 200) items`, actor.ActorID, id, scope, actor.CatalogAdmin, search).Scan(&body)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, body)
}

func (a *app) saveTest(w http.ResponseWriter, r *http.Request, actor access) {
	var in struct {
		Expected  int64               `json:"expected_revision"`
		Title     string              `json:"title"`
		Form      []testform.Question `json:"form"`
		Published bool                `json:"published"`
	}
	if !input(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if !actor.IsManager && !actor.CatalogAdmin || id == "" && !actor.IsManager {
		problem(w, r, errForbidden)
		return
	}
	if id != "" && (!uuid(id) || in.Expected < 1) || id == "" && in.Form == nil ||
		in.Form != nil && (!textValid(in.Title, 200) || testform.Validate(in.Form) != nil) || in.Form == nil && in.Title != "" {
		problem(w, r, errInput)
		return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var version int
	var revision int64
	var owner string
	var wasPublished bool
	if id == "" {
		owner = actor.ActorID
		err = tx.QueryRow(ctx, "INSERT INTO test_templates(owner_id,published) VALUES($1,$2) RETURNING id::text,version,revision", owner, in.Published).Scan(&id, &version, &revision)
	} else {
		err = tx.QueryRow(ctx, "SELECT owner_id::text,version,revision,published FROM test_templates WHERE id=$1 FOR UPDATE", id).Scan(&owner, &version, &revision, &wasPublished)
		if err == nil && !(actor.IsManager && actor.ActorID == owner) && !(actor.CatalogAdmin && wasPublished) {
			err = errForbidden
		}
		if err == nil && revision != in.Expected {
			err = errConflict
		}
		if err == nil {
			if in.Form != nil {
				version++
			}
			revision++
			_, err = tx.Exec(ctx, "UPDATE test_templates SET published=$2,version=$3,revision=$4 WHERE id=$1", id, in.Published, version, revision)
		}
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	if in.Form != nil {
		for _, q := range in.Form {
			for _, competency := range q.Competencies {
				var exists bool
				if !uuid(competency) {
					problem(w, r, errInput)
					return
				}
				err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM competencies WHERE id=$1)", competency).Scan(&exists)
				if err != nil {
					problem(w, r, err)
					return
				}
				if !exists {
					problem(w, r, errInput)
					return
				}
			}
		}
		_, err = tx.Exec(ctx, "INSERT INTO test_versions(template_id,version,title,form) VALUES($1,$2,$3,$4)", id, version, strings.TrimSpace(in.Title), in.Form)
	}
	if err == nil {
		err = publishTestVersions(r, tx, id, owner, version, revision, in.Published)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"id": id, "version": version, "revision": revision, "published": in.Published})
}

func publishTestVersions(r *http.Request, tx pgx.Tx, id, owner string, version int, revision int64, published bool) error {
	ctx := r.Context()
	rows, err := tx.Query(ctx, "SELECT id::text FROM test_versions WHERE template_id=$1 AND version BETWEEN $2 AND $3 ORDER BY version", id, max(1, version-1), version)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, versionID := range ids {
		isCurrent := versionID == ids[len(ids)-1]
		event := "talent.test_version_access_changed.v1"
		if isCurrent {
			event = "talent.test_version_available.v1"
		}
		if err = enqueue(ctx, tx, r, event, versionID, revision, map[string]any{
			"test_version_id": versionID, "template_id": id, "owner_id": owner, "published": isCurrent && published,
		}); err != nil {
			return err
		}
	}
	return nil
}
