package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl/plain"
	"idp-platform/kafkaconsumer"
)

const (
	personKind     = "person"
	departmentKind = "department"
	planKind       = "plan"
	levelKind      = "final"
	profileKind    = "profile"
	competencyKind = "competency"
	goalKind       = "goal"
	reserveKind    = "reserve"
)

var projectedEvents = map[string]string{
	"employee.hired.v1": personKind, "employee.updated.v1": personKind, "employee.deactivated.v1": personKind,
	"employee.organization_changed.v1": departmentKind,
	"development.plan_fact.v1":         planKind,
	"talent.competency_changed.v1":     competencyKind, "talent.profile_changed.v1": profileKind,
	"talent.competency_level_changed.v1": levelKind, "talent.competency_level_changed.v2": levelKind,
	"talent.career_goal_changed.v1": goalKind, "talent.career_goal_changed.v2": goalKind, "talent.reserve_decision_changed.v1": reserveKind,
}

type factEnvelope struct {
	ID          string          `json:"event_id"`
	Type        string          `json:"event_type"`
	Aggregate   string          `json:"aggregate_id"`
	Version     int64           `json:"aggregate_version"`
	Schema      int             `json:"schema_version"`
	At          time.Time       `json:"occurred_at"`
	Correlation string          `json:"correlation_id"`
	Payload     json.RawMessage `json:"payload"`
}

type requirement struct {
	Competency string `json:"competency_id"`
	Level      *int   `json:"level"`
}

type signalPayload struct {
	Recorded       time.Time     `json:"recorded_at"`
	Employee       string        `json:"employee_id"`
	Department     string        `json:"department_id"`
	Position       string        `json:"position_id"`
	TargetProfile  string        `json:"position_profile_id"`
	Hire           string        `json:"hire_id"`
	Profile        string        `json:"profile_id"`
	ProfileVersion int64         `json:"profile_version"`
	Active         *bool         `json:"active"`
	Included       *bool         `json:"included"`
	Competency     string        `json:"competency_id"`
	Level          *int          `json:"level"`
	Mode           string        `json:"mode"`
	Status         string        `json:"status"`
	Revision       int64         `json:"revision"`
	Version        int64         `json:"version"`
	Name           string        `json:"name"`
	Decision       string        `json:"decision_id"`
	Goal           string        `json:"goal_id"`
	Started        time.Time     `json:"started_at"`
	Assessed       time.Time     `json:"assessed_at"`
	Requirements   []requirement `json:"requirements"`
	Adaptation     *bool         `json:"adaptation"`
	Stages         []stage       `json:"stages"`
}

type stage struct {
	ID    string     `json:"id"`
	Due   *time.Time `json:"due_at"`
	Tasks []task     `json:"tasks"`
}

type task struct {
	ID     string     `json:"id"`
	Weight int        `json:"weight"`
	Status string     `json:"status"`
	Due    *time.Time `json:"due_at"`
}

func uuid(s string) bool {
	var id pgtype.UUID
	return len(s) == 36 && id.Scan(s) == nil && id.Valid && strings.ToLower(s) == s
}

func optionalID(s string) bool { return s == "" || uuid(s) }

func validPlan(p signalPayload) bool {
	if !uuid(p.Employee) || p.Adaptation == nil || p.Stages == nil || !slices.Contains([]string{"draft", "active", "completed", "cancelled"}, p.Status) {
		return false
	}
	seen := make(map[string]bool)
	for _, stage := range p.Stages {
		if !uuid(stage.ID) || seen[stage.ID] || stage.Tasks == nil {
			return false
		}
		seen[stage.ID] = true
		for _, task := range stage.Tasks {
			if !uuid(task.ID) || seen[task.ID] || task.Weight < 1 || task.Status == "" {
				return false
			}
			seen[task.ID] = true
		}
	}
	return true
}

func factKeys(event factEnvelope, kind string, p signalPayload) (string, *string, bool) {
	key := event.Aggregate
	var employee *string
	if p.Employee != "" {
		employee = &p.Employee
	}
	switch kind {
	case personKind:
		return key, employee, p.Employee == key && p.Active != nil && optionalID(p.Department) && optionalID(p.Position) && optionalID(p.TargetProfile) && optionalID(p.Hire)
	case departmentKind:
		return key, nil, p.Department == key && p.Name != ""
	case planKind:
		return key, employee, validPlan(p)
	case levelKind:
		return key + ":" + p.Competency, employee, p.Employee == key && uuid(p.Competency) && p.Level != nil &&
			*p.Level >= 0 && p.Mode == "final" && uuid(p.Profile) && p.ProfileVersion >= 1
	case competencyKind:
		return key, nil, p.Competency == key && p.Name != ""
	case profileKind:
		valid := p.Profile == key && p.Version == event.Version && p.Requirements != nil
		seen := make(map[string]bool)
		for _, req := range p.Requirements {
			valid = valid && uuid(req.Competency) && req.Level != nil && *req.Level >= 0 && !seen[req.Competency]
			seen[req.Competency] = true
		}
		return key, nil, valid
	case goalKind:
		return key, employee, p.Employee == key && uuid(p.Profile) && (p.ProfileVersion > 0 || p.Version > 0)
	case reserveKind:
		return key + ":" + p.Profile, employee, p.Employee == key && uuid(p.Profile) && uuid(p.Decision) &&
			p.Included != nil && p.ProfileVersion > 0 && p.Revision == event.Version
	default:
		return key, nil, false
	}
}

func putFact(ctx context.Context, tx pgx.Tx, event factEnvelope) error {
	kind := projectedEvents[event.Type]
	if kind == "" {
		return nil
	}
	var payload signalPayload
	if !uuid(event.Aggregate) || event.Version < 1 || event.Schema != 1 || event.At.IsZero() || json.Unmarshal(event.Payload, &payload) != nil {
		return kafkaconsumer.ErrInvalid
	}
	key, employee, valid := factKeys(event, kind, payload)
	if !valid {
		return kafkaconsumer.ErrInvalid
	}
	at := event.At
	if kind == planKind && !payload.Recorded.IsZero() {
		at = payload.Recorded
	}
	if kind == levelKind && !payload.Assessed.IsZero() {
		at = payload.Assessed
	}
	if kind == goalKind && !payload.Started.IsZero() {
		at = payload.Started
	}
	_, err := tx.Exec(ctx, `INSERT INTO analytics_facts(kind,object_key,revision,employee_id,occurred_at,payload)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, kind, key, event.Version, employee, at, event.Payload)
	return err
}

func sourceOf(topic string) string { return strings.TrimSuffix(topic, ".events.v1") }

func (a *app) streams(store *kafkaconsumer.Store, policy kafkaconsumer.Policy) []*kafkaconsumer.Stream {
	result := make([]*kafkaconsumer.Stream, 0, 3)
	dialer := &kafka.Dialer{Timeout: 5 * time.Second, SASLMechanism: plain.Mechanism{Username: "analytics", Password: os.Getenv("KAFKA_PASSWORD")}}
	for _, source := range []string{"employee", "talent", "development"} {
		reader := kafka.ReaderConfig{Brokers: strings.Split(os.Getenv("KAFKA_BROKERS"), ","), Dialer: dialer, Topic: source + ".events.v1",
			GroupID: "analytics-" + source + "-v1", StartOffset: kafka.FirstOffset, MaxBytes: 8 << 20, MaxWait: time.Second}
		result = append(result, &kafkaconsumer.Stream{Store: store, Policy: policy, Reader: reader, Apply: a.applyEvent})
	}
	return result
}

func (a *app) applyEvent(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	var event factEnvelope
	if err := json.Unmarshal(message.Value, &event); err != nil {
		return kafkaconsumer.ErrInvalid
	}
	event.Correlation = kafkaconsumer.NormalizeEmployeeCorrelation(message.Topic, event.Correlation)
	source := sourceOf(message.Topic)
	if !uuid(event.ID) || !uuid(event.Correlation) ||
		!uuid(event.Aggregate) || event.Aggregate != string(message.Key) || event.Version < 1 || event.Schema != 1 ||
		event.At.IsZero() || !strings.HasPrefix(event.Type, source+".") {
		return kafkaconsumer.ErrInvalid
	}
	if projectedEvents[event.Type] == "" {
		known := make([]string, 0, len(projectedEvents))
		for name := range projectedEvents {
			known = append(known, name)
		}
		return kafkaconsumer.CheckVersion(event.Type, known...)
	}
	if err := putFact(ctx, tx, event); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO analytics_sources(source) VALUES($1) ON CONFLICT(source)
 DO UPDATE SET observed_at=clock_timestamp()`, source)
	return err
}

func analyticsCredential(host string) string {
	if host == "development-plan" {
		host = "development"
	}
	return "ANALYTICS_" + strings.ToUpper(host) + "_TOKEN"
}

func (a *app) sourceRequest(ctx context.Context, host, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+":8080"+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", os.Getenv(analyticsCredential(host)))
	return a.client.Do(req)
}

func (a *app) seed(ctx context.Context, source string) {
	for ctx.Err() == nil {
		err := a.seedSource(ctx, source)
		if err == nil {
			return
		}
		if ctx.Err() == nil {
			slog.Warn("Analytics source history unavailable", "source", source)
		}
		timer := time.NewTimer(15 * time.Second)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
		}
	}
}

func (a *app) seedSource(ctx context.Context, source string) error {
	host, path := source, "/internal/v1/analytics/events"
	if source == "development" {
		host, path = "development-plan", "/internal/v1/analytics/revisions"
	}
	cursor := ""
	var version int64
	for {
		query := url.Values{"after": {cursor}}
		if version > 0 {
			query.Set("revision", strconv.FormatInt(version, 10))
		}
		rows, err := a.seedPage(ctx, host, path+"?"+query.Encode())
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, event := range rows {
			if source == "development" {
				if event.Aggregate < cursor || event.Aggregate == cursor && event.Version <= version {
					return errors.New("non-advancing revision cursor")
				}
				cursor, version = event.Aggregate, event.Version
			} else {
				if !uuid(event.ID) || event.ID <= cursor || projectedEvents[event.Type] == "" || !strings.HasPrefix(event.Type, source+".") {
					return errors.New("invalid event history cursor")
				}
				cursor = event.ID
			}
		}
		tx, err := a.db.Begin(ctx)
		if err != nil {
			return err
		}
		for _, event := range rows {
			if source == "development" {
				event.Type, event.Schema = "development.plan_fact.v1", 1
			}
			if err = putFact(ctx, tx, event); err != nil {
				break
			}
		}
		if err == nil {
			err = tx.Commit(ctx)
		}
		if err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if len(rows) < 100 {
			break
		}
	}
	_, err := a.db.Exec(ctx, `INSERT INTO analytics_sources(source,seeded_at) VALUES($1,clock_timestamp()) ON CONFLICT(source)
 DO UPDATE SET seeded_at=clock_timestamp(),observed_at=clock_timestamp()`, source)
	return err
}

func (a *app) seedPage(ctx context.Context, host, path string) ([]factEnvelope, error) {
	resp, err := a.sourceRequest(ctx, host, path)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected history response %d", resp.StatusCode)
	}
	var rows []factEnvelope
	err = json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&rows)
	return rows, err
}
