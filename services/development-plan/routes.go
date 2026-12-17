package main

import (
	"encoding/json"
	"errors"
	"github.com/golang-jwt/jwt/v5"
	"io"
	"net/http"
	"os"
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
	mux.HandleFunc("POST "+api+"/plans/{id}/attachments", a.protected(false, a.upload))
	mux.HandleFunc("GET "+api+"/plans/{id}/attachments/{attachment}", a.protected(false, a.download))
	mux.HandleFunc("GET /internal/v1/program-catalog", func(w http.ResponseWriter, r *http.Request) {
		if !serviceToken(r, "TALENT_DEVELOPMENT_TOKEN") {
			problem(w, r, errAuth)
			return
		}
		t, err := jwt.Parse(r.Header.Get("X-Actor-Assertion"), func(t *jwt.Token) (any, error) { return a.gatewayKey, nil }, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer("idp-gateway"), jwt.WithAudience("talent"), jwt.WithExpirationRequired())
		if err != nil || t.Claims.(jwt.MapClaims)["request_id"] != r.Header.Get("X-Request-ID") {
			problem(w, r, errAuth)
			return
		}
		allowed, err := a.scopeWithCredential(r, "TALENT_DEVELOPMENT_TOKEN", "talent")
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
func (a *app) talentBasis(r *http.Request, employee string) (json.RawMessage, error) {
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
	if resp.StatusCode != 200 {
		return nil, errors.New("Talent basis unavailable")
	}
	var snapshot json.RawMessage
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&snapshot)
	return snapshot, err
}
