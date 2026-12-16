package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func stage6Database(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	url := os.Getenv("STAGE6_TALENT_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated Talent database with stage 6 migrations")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, ctx
}

func testUUID(t *testing.T, ctx context.Context, tx pgx.Tx) string {
	t.Helper()
	var id string
	if err := tx.QueryRow(ctx, "SELECT gen_random_uuid()::text").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLateTestAssignmentPostgres(t *testing.T) {
	db, ctx := stage6Database(t)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	plan, task, employee, owner, version := testUUID(t, ctx, tx), testUUID(t, ctx, tx), testUUID(t, ctx, tx), testUUID(t, ctx, tx), testUUID(t, ctx, tx)
	assignment := testAssignment{ID: testUUID(t, ctx, tx), Employee: employee, Actor: owner, Version: version,
		Deadline: time.Now().Add(time.Hour), Duration: 600, Revision: 3, Plan: &plan, Task: &task}
	makeEvent := func(kind string) envelope {
		encoded, err := json.Marshal(assignment)
		if err != nil {
			t.Fatal(err)
		}
		return envelope{ID: testUUID(t, ctx, tx), Type: kind, Aggregate: assignment.ID, Version: assignment.Revision,
			Schema: 1, OccurredAt: time.Now(), CorrelationID: testUUID(t, ctx, tx), Payload: encoded}
	}
	// Cancellation may reach Talent before a delayed create while the form is unavailable.
	if err = applyTestAssignment(ctx, tx, makeEvent("development.test_assignment_cancelled.v1")); err != nil {
		t.Fatal(err)
	}
	var template string
	if err = tx.QueryRow(ctx, "INSERT INTO test_templates(owner_id) VALUES($1) RETURNING id::text", owner).Scan(&template); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO test_versions(id,template_id,version,title,form) VALUES($1,$2,1,'Fixture','[]')`, version, template)
	if err != nil {
		t.Fatal(err)
	}
	for _, revision := range []int64{1, 2, 3, 4} {
		assignment.Revision = revision
		if err = applyTestAssignment(ctx, tx, makeEvent("development.test_assignment_requested.v1")); err != nil {
			t.Fatal(err)
		}
	}
	var exists bool
	err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM test_assignments WHERE id=$1)", assignment.ID).Scan(&exists)
	if err != nil || exists {
		t.Fatalf("cancelled assignment was reopened: %v", err)
	}
}

type scopeTransport func(*http.Request) (*http.Response, error)

func (f scopeTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func TestLateCompetencyRulePostgres(t *testing.T) {
	file := os.Getenv("STAGE6_LMS_FIXTURE")
	if file == "" {
		t.Skip("requires records from the stage 6 API fixture")
	}
	db, ctx := stage6Database(t)
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Employee, Manager struct {
			ID string `json:"id"`
		}
		Plan         string
		Competencies []string
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	var revision int64
	var profile, manager string
	err = tx.QueryRow(ctx, "SELECT profile_id::text,manager_id::text,revision FROM employee_projection WHERE employee_id=$1", fixture.Employee.ID).Scan(&profile, &manager, &revision)
	if err != nil {
		t.Fatal(err)
	}
	a := app{db: db, employee: &http.Client{Transport: scopeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/internal/v1/talent/manager-scope/"+fixture.Employee.ID+"/"+manager {
			t.Errorf("unexpected Employee scope endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{\"revision\":" + strconv.FormatInt(revision, 10) + "}"))}, nil
	})}}
	execution := testUUID(t, ctx, tx)
	evidence, err := json.Marshal(map[string]any{
		"rule_execution_id": execution, "rule_id": testUUID(t, ctx, tx), "rule_revision": 1, "plan_id": fixture.Plan,
		"checkpoint_id": testUUID(t, ctx, tx), "employee_id": fixture.Employee.ID, "competency_id": fixture.Competencies[0],
		"level": 1, "mode": "final", "configured_by": manager, "profile_id": profile, "profile_version": 1, "evidence": map[string]string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	event := envelope{ID: testUUID(t, ctx, tx), Aggregate: execution, Version: 1, Schema: 1, OccurredAt: time.Now().Add(-24 * time.Hour),
		CorrelationID: testUUID(t, ctx, tx), Payload: evidence}
	for i := 0; i < 2; i++ {
		if err = a.applyCompetencyRule(ctx, tx, event); err != nil {
			t.Fatal(err)
		}
		event.ID = testUUID(t, ctx, tx)
	}
	var outcome string
	var events int
	err = tx.QueryRow(ctx, `SELECT outcome,(SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='talent.competency_rule_rejected.v1')
 FROM competency_rule_executions WHERE id=$1`, execution).Scan(&outcome, &events)
	if err != nil || outcome != "newer_assessment" || events != 1 {
		t.Fatalf("late rule outcome=%q publications=%d: %v", outcome, events, err)
	}
}
