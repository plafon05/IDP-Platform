package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	testform "idp-platform/talent/internal/domain/testing"
)

func (a *app) registerTesting(mux *http.ServeMux, api string) {
	mux.HandleFunc("GET "+api+"tests", a.protected(false, a.testLibrary))
	mux.HandleFunc("POST "+api+"tests", a.protected(false, a.saveTest))
	mux.HandleFunc("PUT "+api+"tests/{id}", a.protected(false, a.saveTest))
	mux.HandleFunc("GET "+api+"tests/{id}/versions", a.protected(false, a.testLibrary))
	mux.HandleFunc("GET "+api+"tests/{id}/versions/{version}/preview", a.protected(false, a.testPreview))
	const person = "people/{employee}/test-assignments"
	mux.HandleFunc("GET "+api+person, a.protected(false, a.listTestAssignments))
	mux.HandleFunc("POST "+api+person, a.protected(false, a.assignTest))
	mux.HandleFunc("GET "+api+person+"/{id}", a.protected(false, a.getTestAssignment))
	mux.HandleFunc("POST "+api+person+"/{id}/{action}", a.protected(false, a.runTest))
}

func testPagination(r *http.Request) (page, size int, err error) {
	page, size = 1, 20
	if value := r.URL.Query().Get("page"); value != "" {
		page, err = strconv.Atoi(value)
		if err != nil || page < 1 || page > 1_000_000 {
			return 0, 0, errInput
		}
	}
	if value := r.URL.Query().Get("page_size"); value != "" {
		size, err = strconv.Atoi(value)
		if err != nil || size != 20 && size != 50 && size != 100 {
			return 0, 0, errInput
		}
	}
	return page, size, nil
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
	query := r.URL.Query()
	title, topic, author := strings.TrimSpace(query.Get("q")), strings.TrimSpace(query.Get("topic")), strings.TrimSpace(query.Get("author"))
	scope, competency, profile, difficulty := query.Get("scope"), query.Get("competency_id"), query.Get("profile_id"), query.Get("difficulty")
	page, size, err := testPagination(r)
	if err != nil || len(title) > 200 || len(topic) > 200 || len(author) > 200 || strings.ContainsRune(title+topic+author, 0) ||
		scope != "" && scope != "archive" && scope != "library" || competency != "" && !uuid(competency) || profile != "" && !uuid(profile) ||
		difficulty != "" && difficulty != "easy" && difficulty != "medium" && difficulty != "hard" {
		problem(w, r, errInput)
		return
	}
	var body json.RawMessage
	err = a.db.QueryRow(r.Context(), `WITH filtered AS (
 SELECT t.id,t.owner_id,t.revision,t.published,v.id AS test_version_id,v.version,v.title,
 CASE WHEN $3 THEN v.form ELSE (SELECT jsonb_agg((q - 'correct') || jsonb_build_object('points',0) ORDER BY n)
  FROM jsonb_array_elements(v.form) WITH ORDINALITY AS questions(q,n)) END AS form,
 v.instructions,v.topics,v.competency_ids,v.profile_ids,v.difficulty,v.author_name
 FROM test_templates t JOIN test_versions v ON v.template_id=t.id
 WHERE ($2::uuid IS NULL AND v.version=t.version OR $2=t.id)
 AND (($3 AND t.owner_id=$1) OR (t.published AND v.version=t.version))
 AND ($4<>'archive' OR ($3 AND t.owner_id=$1)) AND ($4<>'library' OR t.published)
 AND strpos(lower(v.title),lower($5))>0
 AND ($6='' OR EXISTS(SELECT 1 FROM unnest(v.topics) x WHERE strpos(lower(x),lower($6))>0))
 AND ($7='' OR strpos(lower(COALESCE(v.author_name,'')),lower($7))>0 OR t.owner_id::text=$7)
 AND ($8='' OR NULLIF($8,'')::uuid=ANY(v.competency_ids) OR EXISTS(
   SELECT 1 FROM jsonb_array_elements(v.form) q WHERE q->'competency_ids' ? $8))
 AND ($9='' OR NULLIF($9,'')::uuid=ANY(v.profile_ids))
 AND ($10='' OR v.difficulty=$10)
 ), items AS (SELECT * FROM filtered ORDER BY title,id,version DESC LIMIT $11 OFFSET $12)
 SELECT jsonb_build_object('items',COALESCE((SELECT jsonb_agg(to_jsonb(items) ORDER BY title,id,version DESC) FROM items),'[]'),
 'total',(SELECT count(*) FROM filtered),'page',$13::integer,'page_size',$11::integer)`,
		actor.ActorID, id, actor.IsManager, scope, title, topic, author, competency, profile, difficulty, size, (page-1)*size, page).Scan(&body)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, body)
}

func (a *app) testPreview(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.IsManager && !actor.CatalogAdmin {
		problem(w, r, errForbidden)
		return
	}
	id, version := r.PathValue("id"), r.PathValue("version")
	if !uuid(id) || !uuid(version) {
		problem(w, r, errInput)
		return
	}
	var title, instructions string
	var form []testform.Question
	err := a.db.QueryRow(r.Context(), `SELECT v.title,v.instructions,v.form
 FROM test_versions v JOIN test_templates t ON t.id=v.template_id WHERE v.id=$1 AND t.id=$2
 AND (($3 AND t.owner_id=$4) OR (t.published AND v.version=t.version))`, version, id, actor.IsManager, actor.ActorID).Scan(&title, &instructions, &form)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]any{"title": title, "instructions": instructions, "form": testform.ForParticipant(form)})
}

func (a *app) saveTest(w http.ResponseWriter, r *http.Request, actor access) {
	var in struct {
		Expected     int64               `json:"expected_revision"`
		Title        string              `json:"title"`
		Form         []testform.Question `json:"form"`
		Published    bool                `json:"published"`
		Instructions string              `json:"instructions"`
		Topics       []string            `json:"topics"`
		Competencies []string            `json:"competency_ids"`
		Profiles     []string            `json:"profile_ids"`
		Difficulty   string              `json:"difficulty"`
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
	if len([]rune(in.Instructions)) > 10000 || strings.ContainsRune(in.Instructions, 0) || len(in.Topics) > 20 ||
		len(in.Competencies) > 100 || len(in.Profiles) > 100 || in.Difficulty != "" && in.Difficulty != "easy" && in.Difficulty != "medium" && in.Difficulty != "hard" ||
		in.Form == nil && (in.Instructions != "" || len(in.Topics)+len(in.Competencies)+len(in.Profiles) > 0 || in.Difficulty != "") {
		problem(w, r, errInput)
		return
	}
	for i, topic := range in.Topics {
		if !textValid(topic, 100) {
			problem(w, r, errInput)
			return
		}
		in.Topics[i] = strings.TrimSpace(topic)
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
		if err == nil && !(actor.IsManager && actor.ActorID == owner) && !(actor.CatalogAdmin && wasPublished && in.Form == nil && !in.Published) {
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
		competencies := append([]string{}, in.Competencies...)
		for _, q := range in.Form {
			competencies = append(competencies, q.Competencies...)
		}
		for _, ids := range [][]string{competencies, in.Profiles} {
			for _, id := range ids {
				if !uuid(id) {
					problem(w, r, errInput)
					return
				}
			}
		}
		var valid bool
		err = tx.QueryRow(ctx, `SELECT
 NOT EXISTS(SELECT 1 FROM unnest($1::uuid[]) x WHERE NOT EXISTS(SELECT 1 FROM competencies c WHERE c.id=x))
 AND NOT EXISTS(SELECT 1 FROM unnest($2::uuid[]) x WHERE NOT EXISTS(SELECT 1 FROM position_profiles p WHERE p.id=x))`,
			competencies, in.Profiles).Scan(&valid)
		if err == nil && !valid {
			err = errInput
		}
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO test_versions(template_id,version,title,form,instructions,topics,competency_ids,profile_ids,difficulty,author_name)
 VALUES($1,$2,$3,$4,$5,COALESCE($6::text[],'{}'),COALESCE($7::uuid[],'{}'),COALESCE($8::uuid[],'{}'),$9,NULLIF($10,''))`,
				id, version, strings.TrimSpace(in.Title), in.Form, in.Instructions, in.Topics, in.Competencies, in.Profiles, in.Difficulty, actor.ActorName)
		}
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
