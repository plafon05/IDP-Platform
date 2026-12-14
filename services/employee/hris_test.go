package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestHRISContract(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		status     int
		code       hrisError
	}{
		{"success", `{"records":[],"next_cursor":"opaque","has_more":false}`, 200, ""},
		{"invalid-record", `{"records":[{"target":"EMPLOYEE"}],"next_cursor":"opaque","has_more":false}`, 200, "HRIS_INVALID_RECORD"},
		{"invalid-page", `{"records":[],"next_cursor":"initial","has_more":true}`, 200, "HRIS_INVALID_PAGE"},
		{"server-error", "", 503, "HRIS_HTTP_503"},
		{"timeout", "", 0, "HRIS_TIMEOUT"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Query().Get("cursor") != "initial" || r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("unexpected pull request")
				}
				if tt.status == 0 {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			check(t, err)
			client := server.Client()
			client.Timeout = time.Second
			if tt.status == 0 {
				client.Timeout = 200 * time.Millisecond
			}
			adapter := restHRIS{*endpoint, "fixture", client}
			page, err := adapter.FetchChanges(t.Context(), "initial")
			if tt.code == "" {
				check(t, err)
				if page.Next != "opaque" {
					t.Fatal("invalid next cursor")
				}
			} else if !errors.Is(err, tt.code) {
				t.Fatalf("expected %s, got %v", tt.code, err)
			}
		})
	}
}

func TestPersonnelIntegrationsPostgres(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated Employee database migrated through version 6")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	check(t, err)
	defer db.Close()
	t.Setenv("AUTH_MODE", "OIDC")
	t.Setenv("OIDC_ISSUER", "https://iam.example.test")
	workerApp := &app{db: db, profileExists: func(_ context.Context, id string) (bool, error) {
		return id == "d6b507b2-f896-43c1-9f79-88e1d1b65fad", nil
	}}
	h := &HRISImportService{app: workerApp, source: "fixture", retry: make(chan string, 1)}
	workerApp.hris = h
	var requests atomic.Int32
	var current atomic.Int32
	first, release := make(chan struct{}), make(chan struct{})
	employed, terminated, more := true, false, false
	department := hrisRecord{RecordID: "dept-event", Target: "ORGANIZATION", ExternalID: "engineering", Version: 1, Name: "Engineering"}
	employee := hrisRecord{RecordID: "employee-event", Target: "EMPLOYEE", ExternalID: "employee-1", Version: 1, Name: "Imported Person", Department: "engineering",
		Position: "developer", Qualification: "senior", Email: "fixture-developer@example.test", HireKey: "hire-1", Employed: &employed}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch current.Load() {
		case 0:
			if requests.Add(1) == 1 {
				close(first)
				<-release
			}
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{department, employee}, "page-1", &more})
		case 1:
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{employee}, "page-2", &more})
		case 2:
			w.WriteHeader(503)
		case 3:
			changed := employee
			changed.RecordID, changed.Version, changed.Name = "employee-update", 2, "Updated Person"
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{changed}, "page-3", &more})
		case 7:
			existing := employee
			existing.RecordID, existing.ExternalID, existing.Name, existing.Email = "existing-employee", "employee-2", "Linked Person", "external-email@example.test"
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{existing}, "page-6", &more})
		case 6:
			termination := employee
			termination.RecordID, termination.Version, termination.HireKey, termination.Employed = "employee-termination", 4, "hire-2", &terminated
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{termination}, "page-5", &more})
		case 5:
			conflicting := employee
			conflicting.RecordID, conflicting.Version, conflicting.Name = "collision", 2, "Different snapshot"
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{conflicting}, "page-corrupt", &more})
		case 4:
			changed := employee
			changed.RecordID, changed.Version, changed.HireKey = "employee-rehire", 3, "hire-2"
			_ = json.NewEncoder(w).Encode(hrisPage{[]hrisRecord{changed}, "page-4", &more})
		}
	}))
	defer server.Close()
	endpoint, err := url.Parse(server.URL)
	check(t, err)
	h.client = restHRIS{endpoint: *endpoint, client: server.Client()}
	worker := *h
	var group sync.WaitGroup
	group.Add(1)
	var cycleErr error
	go func() { defer group.Done(); cycleErr = h.RunImportCycle(ctx, "first-operation") }()
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		close(release)
		group.Wait()
		t.Fatalf("worker did not reach HRIS: %v", cycleErr)
	}
	err = worker.RunImportCycle(ctx, "competing-operation")
	close(release)
	group.Wait()
	check(t, err)
	check(t, cycleErr)
	if requests.Load() != 1 {
		t.Fatal("two replicas fetched the same page")
	}
	var pending int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM hris_records WHERE source=$1 AND status='conflict'", h.source).Scan(&pending))
	if pending != 2 {
		t.Fatalf("pending records: %d", pending)
	}
	var adminID string
	check(t, db.QueryRow(ctx, `WITH employee AS (INSERT INTO employees(full_name) VALUES('Fixture HR') RETURNING id)
 INSERT INTO accounts(employee_id,email,confirmed) SELECT id,'fixture-hr@example.test',true FROM employee RETURNING id::text`).Scan(&adminID))
	run := func(in integrationAction) string {
		t.Helper()
		tx, err := db.Begin(ctx)
		check(t, err)
		defer tx.Rollback(ctx)
		result, err := workerApp.applyIntegrationAction(ctx, tx, in, adminID, "test-operation")
		check(t, err)
		check(t, tx.Commit(ctx))
		return result["status"].(string)
	}
	var localPosition string
	check(t, db.QueryRow(ctx, "INSERT INTO positions(name,qualification) VALUES('Platform engineer','Senior') RETURNING id::text").Scan(&localPosition))
	run(integrationAction{Action: "map-position", Position: "developer", Qualification: "senior", PositionID: localPosition, InternalID: "d6b507b2-f896-43c1-9f79-88e1d1b65fad"})
	if run(integrationAction{Action: "create-record", RecordID: department.RecordID}) != "applied" {
		t.Fatal("department not created")
	}
	if run(integrationAction{Action: "create-record", RecordID: employee.RecordID}) != "applied" {
		t.Fatal("employee not created")
	}
	var organizations int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE event_type='employee.organization_changed.v1' AND correlation_id='test-operation'").Scan(&organizations))
	if organizations != 1 {
		t.Fatal("department change was not published to the outbox")
	}
	var employeeID string
	check(t, db.QueryRow(ctx, "SELECT employee_id::text FROM external_employee_mappings WHERE source=$1 AND external_id=$2", h.source, employee.ExternalID).Scan(&employeeID))
	var positionID, positionName string
	check(t, db.QueryRow(ctx, "SELECT position_id::text,position FROM employees WHERE id=$1", employeeID).Scan(&positionID, &positionName))
	if positionID != localPosition || positionName != "Platform engineer" {
		t.Fatal("external codes did not resolve to the selected Employee position")
	}
	external := externalIdentity{Issuer: "https://iam.example.test", Subject: "test-person"}
	if _, err = workerApp.loadExternal(ctx, external); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unlinked identity: %v", err)
	}
	run(integrationAction{Action: "bind-iam", ExternalID: external.Subject, InternalID: employeeID})
	identity, err := workerApp.loadExternal(ctx, external)
	check(t, err)
	if identity.EmployeeID != employeeID || !has(identity, "employee") || has(identity, "hr_admin") {
		t.Fatal("incorrect OIDC role or identity")
	}
	current.Store(1)
	check(t, h.RunImportCycle(ctx, "duplicate"))
	var hires int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='employee.hired.v1'", employeeID).Scan(&hires))
	if hires != 1 {
		t.Fatal("duplicate hire")
	}
	current.Store(2)
	if err = h.RunImportCycle(ctx, "failure"); !errors.Is(err, hrisError("HRIS_HTTP_503")) {
		t.Fatalf("expected transient error, got %v", err)
	}
	var cursor, errorCode, operation string
	var success time.Time
	check(t, db.QueryRow(ctx, "SELECT checkpoint,successful_at,error_code,operation_id FROM sync_state WHERE source=$1", h.source).Scan(&cursor, &success, &errorCode, &operation))
	if cursor != "page-2" || success.IsZero() || errorCode != "HRIS_HTTP_503" || operation != "failure" {
		t.Fatal("lost failure diagnostics or checkpoint")
	}
	current.Store(3)
	check(t, h.RunImportCycle(ctx, "recovery"))
	var name string
	check(t, db.QueryRow(ctx, "SELECT full_name FROM employees WHERE id=$1", employeeID).Scan(&name))
	if name != employee.Name {
		t.Fatal("LOCAL priority lost")
	}
	run(integrationAction{Action: "policy", Group: "name", Owner: "HRIS"})
	if run(integrationAction{Action: "retry-record", RecordID: "employee-update"}) != "applied" {
		t.Fatal("conflict not resolved")
	}
	check(t, db.QueryRow(ctx, "SELECT full_name FROM employees WHERE id=$1", employeeID).Scan(&name))
	if name != "Updated Person" {
		t.Fatal("HRIS priority lost")
	}
	run(integrationAction{Action: "policy", Group: "employment", Owner: "HRIS"})
	current.Store(4)
	check(t, h.RunImportCycle(ctx, "new-hire"))
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='employee.hired.v1'", employeeID).Scan(&hires))
	if hires != 2 {
		t.Fatalf("expected second distinct hire, got %d", hires)
	}
	current.Store(5)
	if err = h.RunImportCycle(ctx, "bad-version"); !errors.Is(err, hrisError("HRIS_VERSION_REUSED")) {
		t.Fatalf("expected version reuse error, got %v", err)
	}
	check(t, db.QueryRow(ctx, "SELECT checkpoint FROM sync_state WHERE source=$1", h.source).Scan(&cursor))
	if cursor != "page-4" {
		t.Fatal("checkpoint advanced on invalid page")
	}
	req := httptest.NewRequest("POST", "/api/v1/integrations/actions", nil)
	denied := httptest.NewRecorder()
	workerApp.integrationAction(denied, req, identity)
	if denied.Code != 403 {
		t.Fatalf("regular employee gained integration access: %d", denied.Code)
	}

	current.Store(6)
	check(t, h.RunImportCycle(ctx, "termination"))
	var deactivations int
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='employee.deactivated.v1'", employeeID).Scan(&deactivations))
	if deactivations != 1 {
		t.Fatal("termination event missing")
	}
	if _, err = workerApp.loadExternal(ctx, external); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("terminated identity: %v", err)
	}
	var existingID, originalHire string
	check(t, db.QueryRow(ctx, `WITH new_employee AS (INSERT INTO employees(full_name) VALUES('Existing Person') RETURNING id,hire_id),
      new_account AS (INSERT INTO accounts(employee_id,email,confirmed) SELECT id,'existing@example.test',true FROM new_employee RETURNING id),
      new_role AS (INSERT INTO role_assignments(account_id,role) SELECT id,'manager' FROM new_account)
      SELECT id::text,hire_id::text FROM new_employee`).Scan(&existingID, &originalHire))
	run(integrationAction{Action: "bind-employee", ExternalID: "employee-2", InternalID: existingID})
	current.Store(7)
	check(t, h.RunImportCycle(ctx, "link-existing"))
	var linkedID, linkedHire, email string
	var manager bool
	check(t, db.QueryRow(ctx, `SELECT e.id::text,h.hire_id::text,a.email,
     EXISTS(SELECT 1 FROM role_assignments WHERE account_id=a.id AND role='manager')
     FROM external_employee_mappings m JOIN employees e ON e.id=m.employee_id
     JOIN hris_hires h ON h.source=m.source AND h.external_id=m.external_id AND h.hire_key=m.last_hire_key
     JOIN accounts a ON a.employee_id=e.id WHERE m.source=$1 AND m.external_id='employee-2'`, h.source).Scan(&linkedID, &linkedHire, &email, &manager))
	if linkedID != existingID || linkedHire != originalHire || email != "existing@example.test" || !manager {
		t.Fatal("linking changed a local identity, hire or account attribute")
	}
	check(t, db.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND event_type='employee.hired.v1'", existingID).Scan(&hires))
	if hires != 0 {
		t.Fatal("linking emitted a spurious hire")
	}

	_, err = db.Exec(ctx, "UPDATE employees SET active=false,hris_employed=true WHERE id=$1", employeeID)
	check(t, err)
	if _, err = workerApp.loadExternal(ctx, external); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("blocked identity: %v", err)
	}
}
