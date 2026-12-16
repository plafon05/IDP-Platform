package main

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"idp-platform/talent/internal/domain/skillgap"
)

func (a *app) recommendations(w http.ResponseWriter, r *http.Request, actor access) {
	if !actor.CanSelf && !actor.CanAssess {
		problem(w, r, errForbidden)
		return
	}
	limit := 20
	if value := r.URL.Query().Get("limit"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 100 {
			problem(w, r, errInput)
			return
		}
		limit = n
	}
	ctx, employee := r.Context(), r.PathValue("employee")
	tx, err := a.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback(ctx)
	position, err := loadPosition(ctx, tx, employee, actor.Revision, false)
	if err != nil {
		problem(w, r, err)
		return
	}
	goal, _, err := loadGoal(ctx, tx, employee)
	if err != nil {
		problem(w, r, err)
		return
	}
	levels, err := levelsFor(ctx, tx, employee, position.Current, goal)
	if err != nil {
		problem(w, r, err)
		return
	}
	var gaps []skillgap.Row
	for _, ref := range []*versionRef{position.Current, goal} {
		report, err := buildReport(ctx, tx, ref, levels)
		if err != nil {
			problem(w, r, err)
			return
		}
		if report != nil {
			gaps = append(gaps, report.Gap...)
		}
	}
	rows, err := tx.Query(ctx, `SELECT c.course_id,c.source_id,c.title,c.url,c.revision,array_agg(m.competency_id::text ORDER BY m.competency_id)
 FROM lms_courses c JOIN lms_course_competencies m USING(source_id,course_id)
 WHERE c.active GROUP BY c.source_id,c.course_id`)
	var courses []skillgap.DevelopmentCandidate
	if err == nil {
		courses, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (skillgap.DevelopmentCandidate, error) {
			item := skillgap.DevelopmentCandidate{Kind: "lms_course"}
			err := row.Scan(&item.ID, &item.SourceID, &item.Title, &item.URL, &item.SourceVersion, &item.Competencies)
			return item, err
		})
	}
	if err != nil {
		courses = nil
	}
	lmsAvailable := a.lms != nil && err == nil
	if lmsAvailable {
		err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM lms_sync_state WHERE source_id=$1 AND feed='courses'
 AND last_success IS NOT NULL AND last_error IS NULL)`, a.lms.Source).Scan(&lmsAvailable)
		if err != nil {
			lmsAvailable = false
		}
	}
	_ = tx.Rollback(ctx)
	data, status, programErr := a.fetchProgramCatalog(r, "recommendations=true")
	programsAvailable := programErr == nil && status == 200
	if programsAvailable {
		candidates, err := programCandidates(data)
		programsAvailable = err == nil
		courses = append(courses, candidates...)
	}
	respond(w, 200, map[string]any{"recommendations": skillgap.Recommend(gaps, courses, limit),
		"programs_available": programsAvailable, "lms_configured": a.lms != nil || a.lmsConfigError, "lms_available": lmsAvailable})
}

func programCandidates(data []byte) ([]skillgap.DevelopmentCandidate, error) {
	var programs []struct {
		ID       string `json:"id"`
		Version  int64  `json:"version"`
		Archived bool   `json:"archived"`
		Content  struct {
			Title        string   `json:"title"`
			Competencies []string `json:"competency_ids"`
			Stages       []struct {
				Tasks []struct {
					ID           string   `json:"id"`
					Title        string   `json:"title"`
					Competencies []string `json:"competency_ids"`
				} `json:"tasks"`
			} `json:"stages"`
		} `json:"content"`
	}
	if err := json.Unmarshal(data, &programs); err != nil {
		return nil, err
	}
	var result []skillgap.DevelopmentCandidate
	for _, program := range programs {
		if program.Archived {
			continue
		}
		competencyIDs := append([]string{}, program.Content.Competencies...)
		for _, stage := range program.Content.Stages {
			for _, task := range stage.Tasks {
				competencyIDs = append(competencyIDs, task.Competencies...)
				result = append(result, skillgap.DevelopmentCandidate{
					ID: task.ID, Kind: "task", Title: task.Title, SourceID: program.ID, SourceVersion: program.Version, Competencies: task.Competencies,
				})
			}
		}
		result = append(result, skillgap.DevelopmentCandidate{
			ID: program.ID, Kind: "plan", Title: program.Content.Title, SourceVersion: program.Version, Competencies: competencyIDs,
		})
	}
	return result, nil
}
