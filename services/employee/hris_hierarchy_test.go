package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestHRISOrganizationParentContract(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		valid        bool
	}{
		{"flat", "", true},
		{"root", `,"parent_department_id":null`, true},
		{"child", `,"parent_department_id":"org-1"`, true},
		{"empty", `,"parent_department_id":""`, false},
		{"invalid type", `,"parent_department_id":15`, false},
		{"invalid key", `,"parent_department_id":" org-1 "`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"records":[{"target":"ORGANIZATION","record_id":"one","external_id":"unit","version":1,"name":"Name"%s}],"next_cursor":"next","has_more":false}`, tc.fields)
			}))
			defer server.Close()
			endpoint, err := url.Parse(server.URL)
			check(t, err)
			page, err := (restHRIS{endpoint: *endpoint, client: server.Client()}).FetchChanges(t.Context(), "")
			if !tc.valid {
				if !errors.Is(err, hrisError("HRIS_INVALID_RECORD")) {
					t.Fatalf("expected invalid record, got %v", err)
				}
				return
			}
			check(t, err)
			if len(page.Records) != 1 || (page.Records[0].ParentDepartment == nil) != (tc.fields == "") {
				t.Fatalf("lost distinction between omitted and supplied parent: %+v", page.Records)
			}
		})
	}
	employee := hrisRecord{Target: "EMPLOYEE", RecordID: "e", ExternalID: "e", Version: 1, Name: "Person",
		HireKey: "hire", Department: "unit", Position: "position", Employed: new(bool), ParentDepartment: json.RawMessage("null")}
	if employee.valid() {
		t.Fatal("employee record accepted a parent department")
	}
}

func TestHRISHierarchyPostgres(t *testing.T) {
	dsn := os.Getenv("INTEGRATION_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires isolated Employee database migrated through version 6")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, dsn)
	check(t, err)
	defer db.Close()
	a := &app{db: db}
	h := &HRISImportService{app: a, source: "hierarchy-fixture"}
	a.hris = h
	var actor string
	check(t, db.QueryRow(ctx, `WITH e AS (INSERT INTO employees(full_name) VALUES('Hierarchy HR') RETURNING id)
 INSERT INTO accounts(employee_id,email,confirmed) SELECT id,'hierarchy-hr@example.test',true FROM e RETURNING id::text`).Scan(&actor))
	admin := identity{AccountID: actor, Roles: []string{"hr_admin"}, External: &externalIdentity{Issuer: "https://fixture.example.test", Subject: "admin"}}
	_, err = db.Exec(ctx, "INSERT INTO role_assignments(account_id,role) VALUES($1,'hr_admin')", actor)
	check(t, err)
	_, err = db.Exec(ctx, "INSERT INTO external_identities(issuer,subject,account_id) VALUES($1,$2,$3)", admin.External.Issuer, admin.External.Subject, actor)
	check(t, err)
	_, err = db.Exec(ctx, "INSERT INTO sync_state(source) VALUES($1)", h.source)
	check(t, err)

	act := func(in integrationAction) map[string]any {
		t.Helper()
		tx, err := db.Begin(ctx)
		check(t, err)
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(820115)")
		check(t, err)
		result, err := a.applyIntegrationAction(ctx, tx, in, actor, "hierarchy-action")
		check(t, err)
		check(t, tx.Commit(ctx))
		return result
	}
	record := func(id string, version int64, parent string) hrisRecord {
		return hrisRecord{Target: "ORGANIZATION", RecordID: fmt.Sprintf("%s-v%d", id, version), ExternalID: id,
			Version: version, Name: id, ParentDepartment: json.RawMessage(parent)}
	}
	page := func(records ...hrisRecord) error {
		t.Helper()
		conn, err := db.Acquire(ctx)
		check(t, err)
		defer conn.Release()
		return h.ApplyDataUseCase(ctx, conn, hrisPage{Records: records, Next: "next", More: new(bool)}, "", "hierarchy-page")
	}
	create := func(r hrisRecord, expected string) {
		t.Helper()
		result := act(integrationAction{Action: "create-record", RecordID: r.RecordID})
		if result["status"] != expected {
			t.Fatalf("create %s: %+v", r.RecordID, result)
		}
	}
	assertReview := func(r hrisRecord, expected, code string) {
		t.Helper()
		var status, actualCode string
		check(t, db.QueryRow(ctx, `SELECT status,COALESCE(detail->>'code','') FROM hris_records
 WHERE source=$1 AND record_id=$2`, h.source, r.RecordID).Scan(&status, &actualCode))
		if status != expected || actualCode != code {
			t.Fatalf("%s: (%s, %s), want (%s, %s)", r.RecordID, status, actualCode, expected, code)
		}
	}
	assertParent := func(id, expected string) {
		t.Helper()
		var parent string
		check(t, db.QueryRow(ctx, `SELECT COALESCE(parent.external_id,'') FROM external_department_mappings m
 JOIN departments d ON d.id=m.department_id LEFT JOIN external_department_mappings parent
 ON parent.source=m.source AND parent.department_id=d.parent_id WHERE m.source=$1 AND m.external_id=$2`, h.source, id).Scan(&parent))
		if parent != expected {
			t.Fatalf("%s parent = %q, want %q", id, parent, expected)
		}
	}

	leaf := record("leaf", 1, `"branch"`)
	branch := record("branch", 1, `"root"`)
	root := record("root", 1, "null")
	// Child records precede the parent records and HR confirms creation in the same order.
	check(t, page(leaf, branch))
	create(leaf, "conflict")
	create(branch, "conflict")
	assertReview(leaf, "conflict", "DEPARTMENT_PARENT_MAPPING_REQUIRED")
	check(t, page(root))
	create(root, "applied")
	assertParent("branch", "root")
	assertParent("leaf", "branch")
	assertReview(leaf, "applied", "")

	// Local priority preserves the edge. Explicit root under HRIS removes it.
	move := record("leaf", 2, `"root"`)
	check(t, page(move))
	assertReview(move, "difference", "")
	assertParent("leaf", "branch")
	act(integrationAction{Action: "policy", Group: "organization", Owner: "HRIS"})
	detach := record("leaf", 3, "null")
	check(t, page(detach))
	assertParent("leaf", "")
	assertReview(move, "obsolete", "")

	// Reverse order in one page. Branch cannot move under root until root stops being its child.
	opposite := record("root", 2, `"branch"`)
	clear := record("branch", 2, "null")
	check(t, page(opposite, clear))
	assertParent("root", "branch")
	assertParent("branch", "")
	assertReview(opposite, "applied", "")

	cycle := record("branch", 3, `"root"`)
	self := record("leaf", 4, `"leaf"`)
	check(t, page(cycle, self))
	assertReview(cycle, "conflict", "DEPARTMENT_CYCLE")
	assertReview(self, "conflict", "DEPARTMENT_CYCLE")
	assertParent("branch", "")
	assertParent("leaf", "")

	// References can wait indefinitely, but a stale pending snapshot must never replace newer data.
	waiting := record("leaf", 5, `"known-later"`)
	check(t, page(waiting))
	assertReview(waiting, "conflict", "DEPARTMENT_PARENT_MAPPING_REQUIRED")
	assertParent("leaf", "")
	fresh := record("leaf", 6, `"root"`)
	check(t, page(fresh))
	assertReview(waiting, "obsolete", "DEPARTMENT_PARENT_MAPPING_REQUIRED")
	var local string
	check(t, db.QueryRow(ctx, "INSERT INTO departments(name) VALUES('Existing parent') RETURNING id::text").Scan(&local))
	act(integrationAction{Action: "bind-department", ExternalID: "known-later", InternalID: local})
	assertParent("leaf", "root")

	awaitBinding := record("leaf", 7, `"another-parent"`)
	check(t, page(awaitBinding))
	check(t, db.QueryRow(ctx, "INSERT INTO departments(name) VALUES('Another parent') RETURNING id::text").Scan(&local))
	act(integrationAction{Action: "bind-department", ExternalID: "another-parent", InternalID: local})
	assertParent("leaf", "another-parent")
	assertReview(awaitBinding, "applied", "")
	editLeaf := func(parentCode string, expected int) {
		t.Helper()
		var id, parent string
		var revision int64
		check(t, db.QueryRow(ctx, `SELECT d.id::text,d.revision,p.department_id::text FROM departments d
 JOIN external_department_mappings m ON m.department_id=d.id
 JOIN external_department_mappings p ON p.source=m.source AND p.external_id=$2
 WHERE m.source=$1 AND m.external_id='leaf'`, h.source, parentCode).Scan(&id, &revision, &parent))
		r := httptest.NewRequest(http.MethodPut, "/api/v1/departments/"+id,
			strings.NewReader(fmt.Sprintf(`{"name":"leaf","revision":%d,"parent_id":%q}`, revision, parent)))
		r.SetPathValue("id", id)
		response := httptest.NewRecorder()
		a.department(response, r, admin)
		if response.Code != expected {
			t.Fatalf("edit department: status %d, body %s", response.Code, response.Body.String())
		}
	}
	// This handler only checks whether an adapter is configured and does not call it.
	h.client = restHRIS{}
	editLeaf("root", http.StatusConflict)
	assertParent("leaf", "another-parent")

	flat := record("leaf", 8, "")
	check(t, page(flat))
	check(t, page(flat))
	assertParent("leaf", "another-parent")
	var revision int64
	check(t, db.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE event_type='employee.organization_changed.v1'
 AND payload->>'department_id'=(SELECT department_id::text FROM external_department_mappings WHERE source=$1 AND external_id='leaf')`, h.source).Scan(&revision))
	if revision != 4 {
		t.Fatalf("expected four actual changes, got %d", revision)
	}
	conflicting := record("leaf", 8, `"root"`)
	conflicting.RecordID = "different"
	if err := page(conflicting); !errors.Is(err, hrisError("HRIS_VERSION_REUSED")) {
		t.Fatalf("version must not be reused for another parent: %v", err)
	}
	assertParent("leaf", "another-parent")

	// Imported reparenting cannot extend a scoped HR grant.
	var ancestor, descendant, employee string
	check(t, db.QueryRow(ctx, "SELECT department_id::text FROM external_department_mappings WHERE source=$1 AND external_id='another-parent'", h.source).Scan(&ancestor))
	check(t, db.QueryRow(ctx, `INSERT INTO employees(full_name,department_id) SELECT 'Child employee',department_id
 FROM external_department_mappings WHERE source=$1 AND external_id='leaf' RETURNING id::text,department_id::text`, h.source).Scan(&employee, &descendant))
	if !a.allowed(ctx, identity{Roles: []string{"hr_admin"}, HRDepartment: &descendant}, employee) {
		t.Fatal("scoped HR lost access to their own department")
	}
	if a.allowed(ctx, identity{Roles: []string{"hr_admin"}, HRDepartment: &ancestor}, employee) {
		t.Fatal("scoped HR inherited access to an imported descendant")
	}
	editLeaf("root", http.StatusOK)
	assertParent("leaf", "root")

	// Binding a child that already exists locally exposes the next unresolved dependency.
	mapping := record("mapped-child", 1, `"mapped-parent"`)
	check(t, page(mapping))
	assertReview(mapping, "conflict", "DEPARTMENT_MAPPING_REQUIRED")
	for _, code := range []string{"mapped-child", "mapped-parent"} {
		check(t, db.QueryRow(ctx, "INSERT INTO departments(name) VALUES($1) RETURNING id::text", code).Scan(&local))
		act(integrationAction{Action: "bind-department", ExternalID: code, InternalID: local})
		if code == "mapped-child" {
			assertReview(mapping, "conflict", "DEPARTMENT_PARENT_MAPPING_REQUIRED")
		}
	}
	assertParent("mapped-child", "mapped-parent")
	assertReview(mapping, "applied", "")
}
