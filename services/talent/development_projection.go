package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func projectDevelopment(ctx context.Context, tx pgx.Tx, event envelope) error {
	var plan struct {
		ID       string   `json:"plan_id"`
		Employee string   `json:"employee_id"`
		Status   string   `json:"status"`
		Revision int64    `json:"revision"`
		Progress *float64 `json:"progress"`
	}
	if json.Unmarshal(event.Payload, &plan) != nil || plan.ID != event.Aggregate || !uuid(plan.Employee) ||
		plan.Revision != event.Version || !slices.Contains([]string{"draft", "active", "completed", "cancelled"}, plan.Status) ||
		plan.Progress != nil && (*plan.Progress < 0 || *plan.Progress > 100) {
		return errInput
	}
	_, err := tx.Exec(ctx, `INSERT INTO development_projection(plan_id,employee_id,revision,adaptation,status,progress,occurred_at)
 VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(plan_id) DO UPDATE SET revision=excluded.revision,status=excluded.status,
 progress=excluded.progress,occurred_at=excluded.occurred_at,synced_at=clock_timestamp()
 WHERE excluded.revision>development_projection.revision`,
		plan.ID, plan.Employee, plan.Revision, strings.HasPrefix(event.Type, "development.adaptation_"), plan.Status, plan.Progress, event.OccurredAt)
	return err
}

func (a *app) seedDevelopment(ctx context.Context) error {
	for after := ""; ; {
		next, err := a.seedProgressPage(ctx, after)
		if err != nil || next == "" {
			return err
		}
		after = next
	}
}

func (a *app) seedProgressPage(ctx context.Context, after string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://development-plan:8080/internal/v1/development/progress-snapshot?after="+after, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Service-Token", os.Getenv("TALENT_DEVELOPMENT_TOKEN"))
	res, err := a.employee.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", errors.New("Development snapshot unavailable")
	}
	var rows []json.RawMessage
	if err = json.NewDecoder(io.LimitReader(res.Body, 512<<10)).Decode(&rows); err != nil {
		return "", err
	}
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	last := after
	for _, row := range rows {
		var key struct {
			ID         string    `json:"plan_id"`
			Adaptation bool      `json:"adaptation"`
			Revision   int64     `json:"revision"`
			At         time.Time `json:"occurred_at"`
		}
		if json.Unmarshal(row, &key) != nil || !uuid(key.ID) || key.ID <= last || key.Revision < 1 || key.At.IsZero() {
			return "", errors.New("invalid Development snapshot record")
		}
		kind := "development.plan_updated.v1"
		if key.Adaptation {
			kind = "development.adaptation_updated.v1"
		}
		if err = projectDevelopment(ctx, tx, envelope{Type: kind, Aggregate: key.ID, Version: key.Revision, OccurredAt: key.At, Payload: row}); err != nil {
			return "", err
		}
		last = key.ID
	}
	if len(rows) < 100 {
		last = ""
	}
	return last, tx.Commit(ctx)
}

func (a *app) syncDevelopment(ctx context.Context) {
	for ctx.Err() == nil {
		delay := time.Hour
		if err := a.seedDevelopment(ctx); err != nil {
			if ctx.Err() == nil {
				slog.Warn("Talent development snapshot incomplete")
			}
			delay = 15 * time.Second
		}
		pause(ctx, delay)
	}
}
