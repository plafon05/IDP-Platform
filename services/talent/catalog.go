package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"idp-platform/talent/internal/domain/skillgap"
)

func (a *app) catalog(w http.ResponseWriter, r *http.Request, allowed access) {
	var data json.RawMessage
	err := a.db.QueryRow(r.Context(), `SELECT jsonb_build_object(
 'can_manage',$1::boolean,
 'groups',(SELECT COALESCE(jsonb_agg(to_jsonb(g) ORDER BY name,id),'[]') FROM competency_groups g),
 'competencies',(SELECT COALESCE(jsonb_agg(to_jsonb(c) || jsonb_build_object('levels',
  (SELECT jsonb_agg(to_jsonb(l)-'competency_id' ORDER BY level) FROM competency_scale_levels l WHERE l.competency_id=c.id)) ORDER BY name,id),'[]') FROM competencies c),
 'profiles',(SELECT COALESCE(jsonb_agg(to_jsonb(p) ORDER BY name,id),'[]') FROM position_profiles p),
 'transitions',(SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY from_profile_id,to_profile_id),'[]') FROM career_transitions t)
 )`, allowed.CatalogAdmin).Scan(&data)
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *app) saveGroup(w http.ResponseWriter, r *http.Request, _ access) {
	var in struct {
		Name string `json:"name"`
	}
	if !input(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if !textValid(in.Name, 200) || id != "" && !uuid(id) {
		problem(w, r, errInput)
		return
	}
	name := strings.TrimSpace(in.Name)
	var err error
	status := 200
	if id == "" {
		status = 201
		err = a.db.QueryRow(r.Context(), "INSERT INTO competency_groups(name) VALUES($1) RETURNING id::text", name).Scan(&id)
	} else {
		err = a.db.QueryRow(r.Context(), "UPDATE competency_groups SET name=$2 WHERE id=$1 RETURNING id::text", id, name).Scan(&id)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, status, map[string]string{"id": id})
}

func (a *app) saveCompetency(w http.ResponseWriter, r *http.Request, allowed access) {
	var in struct {
		GroupID     string   `json:"group_id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Revision    int64    `json:"revision"`
		Levels      []string `json:"levels"`
		LevelNames  []string `json:"level_names"`
	}
	if !input(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if !uuid(in.GroupID) || !textValid(in.Name, 200) || len([]rune(in.Description)) > 2000 || strings.ContainsRune(in.Description, 0) ||
		id == "" && (len(in.Levels) < 2 || len(in.Levels) > 20 || in.Revision != 0 || in.LevelNames != nil && len(in.LevelNames) != len(in.Levels)) || id != "" && (!uuid(id) || in.Revision < 1 || in.Levels != nil || in.LevelNames != nil && (len(in.LevelNames) < 2 || len(in.LevelNames) > 20)) {
		problem(w, r, errInput)
		return
	}
	for _, description := range in.Levels {
		if !textValid(description, 1000) {
			problem(w, r, errInput)
			return
		}
	}
	for _, name := range in.LevelNames {
		if !textValid(name, 200) {
			problem(w, r, errInput)
			return
		}
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)

	var revision int64
	status := 200
	if id == "" {
		status = 201
		err = tx.QueryRow(ctx, "INSERT INTO competencies(group_id,name,description) VALUES($1,$2,$3) RETURNING id::text,revision",
			in.GroupID, strings.TrimSpace(in.Name), in.Description).Scan(&id, &revision)
		if err == nil {
			_, err = tx.Exec(ctx, `INSERT INTO competency_scale_levels(competency_id,level,description,name)
 SELECT $1,n,btrim(description),btrim(name) FROM unnest($2::text[],$3::text[]) WITH ORDINALITY AS levels(description,name,n)`, id, in.Levels, in.LevelNames)
		}
	} else {
		err = tx.QueryRow(ctx, `UPDATE competencies SET group_id=$2,name=$3,description=$4,revision=revision+1
 WHERE id=$1 AND revision=$5 RETURNING revision`, id, in.GroupID, strings.TrimSpace(in.Name), in.Description, in.Revision).Scan(&revision)
		if err == pgx.ErrNoRows {
			err = errConflict
		}
	}
	if err == nil && id != "" && status == 200 && in.LevelNames != nil {
		var missing, total int
		err = tx.QueryRow(ctx, `SELECT count(*) FILTER(WHERE name IS NULL),count(*) FROM competency_scale_levels WHERE competency_id=$1`, id).Scan(&missing, &total)
		if err == nil && (total != len(in.LevelNames) || missing == 0) {
			err = errInput
		}
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE competency_scale_levels l SET name=btrim(entries.name)
 FROM unnest($2::text[]) WITH ORDINALITY AS entries(name,n)
 WHERE l.competency_id=$1 AND l.level=entries.n AND l.name IS NULL`, id, in.LevelNames)
		}
	}

	if err == nil {
		err = enqueue(ctx, tx, r, "talent.competency_changed.v1", id, revision, map[string]any{
			"competency_id": id, "group_id": in.GroupID, "name": strings.TrimSpace(in.Name), "author_id": allowed.ActorID,
		})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, status, map[string]any{"id": id, "revision": revision})
}

type versionRef struct {
	ProfileID string `json:"profile_id"`
	Version   int    `json:"version"`
}

func (a *app) saveProfile(w http.ResponseWriter, r *http.Request, allowed access) {
	var in struct {
		Name         string                 `json:"name"`
		BaseVersion  int                    `json:"base_version"`
		Requirements []skillgap.Requirement `json:"requirements"`
	}
	if !input(w, r, &in) {
		return
	}
	id := r.PathValue("id")
	if id == "" && (!textValid(in.Name, 200) || in.BaseVersion != 0) ||
		id != "" && (!uuid(id) || in.BaseVersion < 1 || in.Name != "") || len(in.Requirements) < 1 || len(in.Requirements) > 200 {
		problem(w, r, errInput)
		return
	}
	competencies := make([]string, 0, len(in.Requirements))
	levels := make([]int32, 0, len(in.Requirements))
	seen := make(map[string]bool)
	for _, requirement := range in.Requirements {
		key := strings.ToLower(requirement.CompetencyID)
		if !uuid(key) || requirement.Level < 1 || requirement.Level > 20 || seen[key] {
			problem(w, r, errInput)
			return
		}
		seen[key] = true
		competencies = append(competencies, key)
		levels = append(levels, int32(requirement.Level))
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	var version int
	if id == "" {
		err = tx.QueryRow(ctx, "INSERT INTO position_profiles(name) VALUES($1) RETURNING id::text,version", strings.TrimSpace(in.Name)).Scan(&id, &version)
	} else {
		err = tx.QueryRow(ctx, "UPDATE position_profiles SET version=version+1 WHERE id=$1 AND version=$2 RETURNING version", id, in.BaseVersion).Scan(&version)
		if err == pgx.ErrNoRows {
			err = errConflict
		}
	}
	if err == nil {
		_, err = tx.Exec(ctx, "INSERT INTO position_profile_versions(profile_id,version,created_by) VALUES($1,$2,$3)", id, version, allowed.ActorID)
	}
	if err == nil {
		_, err = tx.Exec(ctx, `INSERT INTO profile_requirements(profile_id,version,competency_id,level)
 SELECT $1,$2,competency_id::uuid,level FROM unnest($3::text[],$4::int[]) AS r(competency_id,level)`, id, version, competencies, levels)
	}
	if err == nil {
		err = enqueue(ctx, tx, r, "talent.profile_changed.v1", id, int64(version), map[string]any{
			"profile_id": id, "version": version, "requirements": in.Requirements, "author_id": allowed.ActorID,
		})
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 201, versionRef{ProfileID: id, Version: version})
}

func profileData(ctx context.Context, db pgx.Tx, ref versionRef) ([]skillgap.Requirement, error) {
	rows, err := db.Query(ctx, `SELECT competency_id::text,level FROM profile_requirements
 WHERE profile_id=$1 AND version=$2 ORDER BY competency_id`, ref.ProfileID, ref.Version)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (skillgap.Requirement, error) {
		var requirement skillgap.Requirement
		err := row.Scan(&requirement.CompetencyID, &requirement.Level)
		return requirement, err
	})
}

func (a *app) profileVersions(w http.ResponseWriter, r *http.Request, _ access) {
	id := r.PathValue("id")
	version, valid := pathVersion(r.PathValue("version"))
	if !uuid(id) || r.PathValue("version") != "" && !valid {
		problem(w, r, errInput)
		return
	}
	var data json.RawMessage
	ctx := r.Context()
	var err error
	if valid {
		err = a.db.QueryRow(ctx, `SELECT to_jsonb(v) || jsonb_build_object('name',p.name,'requirements',
 (SELECT jsonb_agg(jsonb_build_object('competency_id',competency_id,'level',level) ORDER BY competency_id)
 FROM profile_requirements WHERE profile_id=v.profile_id AND version=v.version))
 FROM position_profile_versions v JOIN position_profiles p ON p.id=v.profile_id
 WHERE v.profile_id=$1 AND v.version=$2`, id, version).Scan(&data)
	} else {
		err = a.db.QueryRow(ctx, `SELECT COALESCE(jsonb_agg(to_jsonb(v) ORDER BY version DESC),'[]')
 FROM position_profile_versions v WHERE profile_id=$1`, id).Scan(&data)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, data)
}

func (a *app) saveTransition(w http.ResponseWriter, r *http.Request, _ access) {
	from, to := r.PathValue("from"), r.PathValue("to")
	if !uuid(from) || !uuid(to) || strings.EqualFold(from, to) {
		problem(w, r, errInput)
		return
	}
	var err error
	if r.Method == http.MethodDelete {
		_, err = a.db.Exec(r.Context(), "DELETE FROM career_transitions WHERE from_profile_id=$1 AND to_profile_id=$2", from, to)
	} else {
		var in struct {
			Description string `json:"description"`
		}
		if !input(w, r, &in) {
			return
		}
		if !textValid(in.Description, 1000) {
			problem(w, r, errInput)
			return
		}
		_, err = a.db.Exec(r.Context(), `INSERT INTO career_transitions(from_profile_id,to_profile_id,description) VALUES($1,$2,$3)
 ON CONFLICT(from_profile_id,to_profile_id) DO UPDATE SET description=excluded.description`, from, to, strings.TrimSpace(in.Description))
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	w.WriteHeader(204)
}
