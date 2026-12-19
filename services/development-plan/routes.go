package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

func (a *app) register(mux *http.ServeMux) {
	const api = "/api/v1/development"
	a.registerAdaptation(mux, api)
	mux.HandleFunc("GET /internal/v1/analytics/revisions", a.analyticsRevisions)
	mux.HandleFunc("GET /internal/v1/development/progress-snapshot", a.progressSnapshot)
	mux.HandleFunc("GET /internal/v1/reminders/{id}/valid", a.currentReminder)
	mux.HandleFunc("GET "+api+"/programs", a.protected(false, a.programs))
	mux.HandleFunc("POST "+api+"/programs", a.protected(false, a.saveProgram))
	mux.HandleFunc("POST "+api+"/programs/{id}/commands", a.protected(false, a.saveProgram))
	mux.HandleFunc("GET "+api+"/programs/{id}/attachments", a.protected(false, a.programAttachments))
	mux.HandleFunc("POST "+api+"/programs/{id}/attachments", a.protected(false, a.upload))
	mux.HandleFunc("GET "+api+"/programs/{id}/attachments/{attachment}", a.protected(false, a.download))
	mux.HandleFunc("GET "+api+"/programs/{id}/versions", a.protected(false, a.programVersions))
	mux.HandleFunc("GET "+api+"/plans", a.protected(false, a.listPlans))
	mux.HandleFunc("POST "+api+"/plans", a.protected(false, a.createPlan))
	mux.HandleFunc("GET "+api+"/plans/{id}", a.protected(false, a.getPlan))
	mux.HandleFunc("POST "+api+"/plans/{id}/commands", a.protected(false, a.mutatePlan))
	mux.HandleFunc("GET "+api+"/plans/{id}/history", a.protected(false, a.history))
	mux.HandleFunc("GET "+api+"/plans/{id}/tasks/{task}/history", a.protected(false, a.taskHistory))
	mux.HandleFunc("POST "+api+"/plans/{id}/attachments", a.protected(false, a.upload))
	mux.HandleFunc("GET "+api+"/plans/{id}/attachments/{attachment}", a.protected(false, a.download))
	mux.HandleFunc("GET /internal/v1/program-catalog", func(w http.ResponseWriter, r *http.Request) {
		allowed, err := a.scopeWithCredential(r, "TALENT_DEVELOPMENT_TOKEN", "catalog:read")
		if err != nil {
			problem(w, r, err)
			return
		}
		if r.URL.Query().Get("recommendations") == "true" && !allowed.IsManager && !allowed.CatalogAdmin {
			a.programList(w, r, allowed, true)
			return
		}
		a.programs(w, r, allowed)
	})
}
func (a *app) talentBasis(r *http.Request, employee string, personnelRevision int64) (json.RawMessage, error) {
	req, err := http.NewRequestWithContext(r.Context(), "GET", "http://talent:8080/internal/v1/development/people/"+employee+"/basis", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("DEVELOPMENT_TALENT_TOKEN"))
	req.Header.Set("X-Actor-Assertion", r.Header.Get("X-Actor-Assertion"))
	req.Header.Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	resp, err := a.employee.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return nil, errProjection
	}
	if resp.StatusCode != 200 {
		return nil, errors.New("Talent basis unavailable")
	}
	var snapshot json.RawMessage
	if err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&snapshot); err != nil {
		return nil, err
	}
	var basis struct {
		Employee string          `json:"employee_id"`
		Captured time.Time       `json:"captured_at"`
		Revision int64           `json:"personnel_revision"`
		Current  json.RawMessage `json:"current"`
		Target   json.RawMessage `json:"target"`
	}
	if err = json.Unmarshal(snapshot, &basis); err != nil {
		return nil, err
	}
	if basis.Employee != employee || basis.Captured.IsZero() || basis.Current == nil || basis.Target == nil {
		return nil, errors.New("incomplete Talent basis")
	}
	if basis.Revision != personnelRevision {
		return nil, errProjection
	}
	for _, profile := range []json.RawMessage{basis.Current, basis.Target} {
		if string(profile) == "null" {
			continue
		}
		var ref struct {
			ID      string `json:"profile_id"`
			Version int    `json:"version"`
		}
		if err = json.Unmarshal(profile, &ref); err != nil || !uuid(ref.ID) || ref.Version < 1 {
			return nil, errors.New("invalid Talent profile reference")
		}
	}
	return snapshot, nil
}
