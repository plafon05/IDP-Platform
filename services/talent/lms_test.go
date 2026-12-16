package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"idp-platform/talent/internal/infrastructure/lms"
)

func TestLMSHTTPSContract(t *testing.T) {
	var state atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-secret" || r.URL.Query().Get("cursor") != "a+b" {
			t.Error("unexpected LMS pull request")
			w.WriteHeader(401)
			return
		}
		switch state.Load() {
		case 1:
			w.WriteHeader(502)
		case 2:
			_, _ = w.Write([]byte(`{"items":[`))
		case 3:
			select {
			case <-r.Context().Done():
			case <-time.After(time.Second):
			}
		default:
			_, _ = w.Write([]byte(`{"items":[{"course_id":"sql-101","title":"SQL","url":"https://training.example.test/sql","revision":1,"active":true}],"next_cursor":"next"}`))
		}
	}))
	defer server.Close()
	config := lms.Config{Source: "fixture", CoursesURL: server.URL + "/courses", ResultsURL: server.URL + "/results", Token: "fixture-secret", Interval: time.Minute}
	client, err := lms.New(config, server.Client().Transport, 150*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []int32{0, 1, 2, 3, 0} {
		state.Store(id)
		data, err := lms.Fetch[lms.Course](context.Background(), client, client.CoursesURL, "a+b")
		if id != 0 {
			if err == nil {
				t.Fatalf("failure %d accepted", id)
			}
		} else if err != nil || len(data.Items) != 1 || *data.Next != "next" || data.Items[0].ID != "sql-101" {
			t.Fatalf("bad page: %v %v", data, err)
		}
	}
	untrusted, err := lms.New(config, nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = lms.Fetch[lms.Course](context.Background(), untrusted, untrusted.CoursesURL, "a+b"); err == nil {
		t.Fatal("accepted an untrusted HTTPS certificate")
	}
	config.CoursesURL = "http://training.example.test"
	if _, err = lms.New(config, nil, time.Second); err == nil {
		t.Fatal("accepted cleartext endpoint")
	}
}

func TestLMSPostgres(t *testing.T) {
	url := os.Getenv("STAGE6_TALENT_DATABASE_URL")
	if url == "" {
		t.Skip("requires an isolated Talent database with Stage 6 migrations")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var employee, source string
	if file := os.Getenv("STAGE6_LMS_FIXTURE"); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var data struct {
			Source   string `json:"source"`
			Employee struct {
				ID string `json:"id"`
			} `json:"employee"`
		}
		if err = json.Unmarshal(raw, &data); err != nil {
			t.Fatal(err)
		}
		employee, source = data.Employee.ID, data.Source
	} else {
		err = db.QueryRow(ctx, `INSERT INTO employee_projection(employee_id,hire_id,position,active,revision)
 VALUES(gen_random_uuid(),gen_random_uuid(),'Fixture',true,1) RETURNING employee_id::text,gen_random_uuid()::text`).Scan(&employee, &source)
		if err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(ctx, "INSERT INTO lms_employee_mappings(source_id,external_id,employee_id) VALUES($1,'employee-lms',$2) ON CONFLICT DO NOTHING", source, employee)
	if err != nil {
		t.Fatal(err)
	}
	var fail atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-secret" {
			w.WriteHeader(401)
			return
		}
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		cursor := r.URL.Query().Get("cursor")
		if cursor != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "next_cursor": cursor})
			return
		}
		data := map[string]any{"next_cursor": "tail"}
		if r.URL.Path == "/courses" {
			data["items"] = []any{map[string]any{"course_id": "one", "title": "Course", "url": "https://training.example.test", "revision": 1, "active": true},
				map[string]any{"course_id": "old", "title": "Old training", "url": "https://training.example.test/old", "revision": 1, "active": true}}
		} else {
			data["items"] = []any{map[string]any{"result_id": "one-result", "course_id": "one", "employee_id": "employee-lms", "revision": 1,
				"completed": true, "result_at": time.Now().Add(-time.Millisecond), "score": 88, "assignment_id": "enrolment-12"},
				map[string]any{"result_id": "old-result", "course_id": "old", "employee_id": "employee-lms", "revision": 1, "completed": true, "result_at": time.Now().Add(-48 * time.Hour)}}
		}
		_ = json.NewEncoder(w).Encode(data)
	}))
	defer server.Close()
	client, err := lms.New(lms.Config{Source: source, CoursesURL: server.URL + "/courses", ResultsURL: server.URL + "/results",
		Token: "fixture-secret", Interval: time.Minute}, server.Client().Transport, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	a := app{db: db, lms: client}
	for _, feed := range []string{"courses", "results"} {
		if _, err := a.lmsPage(ctx, feed); err != nil {
			t.Fatalf("%s synchronization: %v", feed, err)
		}
	}
	fail.Store(true)
	if _, err := a.lmsPage(ctx, "results"); err == nil {
		t.Fatal("LMS 503 ignored")
	}
	var cursor string
	if err = db.QueryRow(ctx, "SELECT cursor FROM lms_sync_state WHERE source_id=$1 AND feed='results'", source).Scan(&cursor); err != nil || cursor != "tail" {
		t.Fatalf("provider failure changed the cursor: %q %v", cursor, err)
	}
	workerCtx, stop := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); a.syncLMS(workerCtx) }()
	defer func() { stop(); <-workerDone }()
	for {
		var unhealthy int
		err = db.QueryRow(ctx, `SELECT count(*) FROM lms_sync_state WHERE source_id=$1 AND last_error='LMS HTTP 503'
  AND last_success IS NOT NULL AND cursor='tail'`, source).Scan(&unhealthy)
		if err != nil {
			t.Fatal(err)
		}
		if unhealthy == 2 {
			break
		}
		if !pause(ctx, 20*time.Millisecond) {
			t.Fatal("provider error was not persisted")
		}
	}
	stop()
	<-workerDone
	fail.Store(false)
	if more, err := a.lmsPage(ctx, "results"); err != nil || more {
		t.Fatalf("restart: %t %v", more, err)
	}
	var recovered bool
	err = db.QueryRow(ctx, "SELECT last_error IS NULL FROM lms_sync_state WHERE source_id=$1 AND feed='results'", source).Scan(&recovered)
	if err != nil || !recovered {
		t.Fatalf("failure status did not clear after recovery: %v", err)
	}
	var count int
	err = db.QueryRow(ctx, `SELECT count(*) FROM outbox WHERE event_type='talent.lms_result_updated.v1'
 AND payload->>'source_id'=$1 AND payload->>'employee_id'=$2 AND payload->>'score'='88'`, source, employee).Scan(&count)
	if err != nil || count != 1 {
		t.Fatalf("result publication count %d: %v", count, err)
	}
}
