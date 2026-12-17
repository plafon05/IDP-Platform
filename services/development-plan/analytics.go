package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

type taskFact struct {
	ID     string     `json:"id"`
	Weight int        `json:"weight"`
	Status string     `json:"status"`
	Due    *time.Time `json:"due_at"`
}
type stageFact struct {
	ID    string     `json:"id"`
	Due   *time.Time `json:"due_at"`
	Tasks []taskFact `json:"tasks"`
}
type planFact struct {
	Recorded   time.Time   `json:"recorded_at"`
	Employee   string      `json:"employee_id"`
	Adaptation bool        `json:"adaptation"`
	Status     string      `json:"status"`
	Stages     []stageFact `json:"stages"`
}

func factOf(p plan, recorded time.Time) planFact {
	f := planFact{Recorded: recorded, Employee: p.Employee, Adaptation: p.Hire != nil, Status: p.Status, Stages: make([]stageFact, 0, len(p.Content.Stages))}
	for _, s := range p.Content.Stages {
		stage := stageFact{ID: s.ID, Due: s.DueAt, Tasks: make([]taskFact, 0, len(s.Tasks))}
		for _, t := range s.Tasks {
			stage.Tasks = append(stage.Tasks, taskFact{ID: t.ID, Weight: t.Weight, Status: t.Status, Due: t.DueAt})
		}
		f.Stages = append(f.Stages, stage)
	}
	return f
}

func (a *app) analyticsRevisions(w http.ResponseWriter, r *http.Request) {
	if !serviceToken(r, "ANALYTICS_DEVELOPMENT_TOKEN") {
		problem(w, r, errAuth)
		return
	}
	id, after := r.URL.Query().Get("after"), r.URL.Query().Get("revision")
	var revision int64
	if id != "" {
		var err error
		revision, err = strconv.ParseInt(after, 10, 64)
		if !uuid(id) || err != nil || revision < 1 {
			problem(w, r, errInput)
			return
		}
	}
	rows, err := a.db.Query(r.Context(), `SELECT plan_id::text,revision,occurred_at,snapshot FROM plan_revisions
 WHERE NULLIF($1,'') IS NULL OR (plan_id,revision)>(NULLIF($1,'')::uuid,$2)
 ORDER BY plan_id,revision LIMIT 100`, id, revision)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	type revisionFact struct {
		ID       string    `json:"aggregate_id"`
		Revision int64     `json:"aggregate_version"`
		At       time.Time `json:"occurred_at"`
		Payload  planFact  `json:"payload"`
	}
	result := make([]revisionFact, 0, 100)
	for rows.Next() {
		var entry revisionFact
		var snapshot []byte
		if err = rows.Scan(&entry.ID, &entry.Revision, &entry.At, &snapshot); err != nil {
			problem(w, r, err)
			return
		}
		var p plan
		if err = json.Unmarshal(snapshot, &p); err != nil {
			problem(w, r, err)
			return
		}
		entry.Payload = factOf(p, entry.At)
		result = append(result, entry)
	}
	if err = rows.Err(); err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, result)
}
