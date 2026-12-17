package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"idp-platform/development-plan/internal/domain"
)

func syncReminders(ctx context.Context, tx pgx.Tx, p *plan) error {
	desired := map[domain.Reminder]bool{}
	if p.Status == "active" {
		for _, item := range domain.Reminders(p.Content) {
			desired[item] = true
		}
	}
	type stored struct {
		id   string
		item domain.Reminder
	}
	rows, err := tx.Query(ctx, `SELECT id::text,object_id::text,object_type,kind,deadline,fire_at FROM plan_reminders
 WHERE plan_id=$1 AND cancelled_at IS NULL`, p.ID)
	if err != nil {
		return err
	}
	entries, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (stored, error) {
		var value stored
		item := &value.item
		err := row.Scan(&value.id, &item.Object, &item.Type, &item.Kind, &item.Deadline, &item.Fire)
		item.Deadline, item.Fire = item.Deadline.UTC(), item.Fire.UTC()
		return value, err
	})
	if err != nil {
		return err
	}
	var obsolete []string
	for _, entry := range entries {
		if desired[entry.item] {
			delete(desired, entry.item)
		} else {
			obsolete = append(obsolete, entry.id)
		}
	}
	if len(obsolete) > 0 {
		if _, err = tx.Exec(ctx, "UPDATE plan_reminders SET cancelled_at=clock_timestamp() WHERE id=ANY($1::uuid[])", obsolete); err != nil {
			return err
		}
	}
	batch := &pgx.Batch{}
	for item := range desired {
		batch.Queue(`INSERT INTO plan_reminders(plan_id,object_id,object_type,kind,deadline,fire_at)
 SELECT $1,$2,$3,$4,$5,$6 WHERE $4='overdue' OR $6>clock_timestamp()`, p.ID, item.Object, item.Type, item.Kind, item.Deadline, item.Fire)
	}
	return tx.SendBatch(ctx, batch).Close()
}

func (a *app) reminderWorker(ctx context.Context, interval time.Duration) {
	for ctx.Err() == nil {
		for i := 0; i < 100 && ctx.Err() == nil; i++ {
			operation, cancel := context.WithTimeout(ctx, 8*time.Second)
			err := a.emitReminders(operation)
			cancel()
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("Development reminder processing unavailable")
				}
				break
			}
		}
		pause(ctx, interval)
	}
}

func (a *app) emitReminders(ctx context.Context) error {
	tx, err := a.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var planID, employee string
	var revision int64
	err = tx.QueryRow(ctx, `SELECT p.id::text,p.employee_id::text,p.revision FROM plans p WHERE p.status='active' AND EXISTS(
 SELECT 1 FROM plan_reminders r WHERE r.plan_id=p.id AND r.emitted_at IS NULL AND r.cancelled_at IS NULL AND fire_at<=clock_timestamp())
 ORDER BY p.id FOR UPDATE OF p SKIP LOCKED LIMIT 1`).Scan(&planID, &employee, &revision)
	if err != nil {
		return err
	}
	var id, object, objectType, kind, correlationID string
	var deadline, now time.Time
	err = tx.QueryRow(ctx, `SELECT id::text,object_id::text,object_type,kind,deadline,clock_timestamp(),gen_random_uuid()::text FROM plan_reminders
 WHERE plan_id=$1 AND emitted_at IS NULL AND cancelled_at IS NULL AND fire_at<=clock_timestamp() ORDER BY fire_at,id LIMIT 1`, planID).
		Scan(&id, &object, &objectType, &kind, &deadline, &now, &correlationID)
	if err != nil {
		return err
	}
	if kind == "due" && !now.Before(deadline) {
		_, err = tx.Exec(ctx, "UPDATE plan_reminders SET cancelled_at=clock_timestamp() WHERE id=$1", id)
	} else {
		request, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
		if reqErr != nil {
			return reqErr
		}
		request.Header.Set("X-Request-ID", correlationID)
		event := "development.deadline_reminder_due.v1"
		if kind == "overdue" {
			event = "development.deadline_overdue.v1"
		}
		err = enqueue(ctx, tx, request, event, planID, revision, map[string]any{
			"reminder_id": id, "plan_id": planID, "employee_id": employee, "object_id": object, "object_type": objectType, "deadline": deadline, "revision": revision,
		})
		if err == nil {
			_, err = tx.Exec(ctx, "UPDATE plan_reminders SET emitted_at=clock_timestamp() WHERE id=$1", id)
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (a *app) currentReminder(w http.ResponseWriter, r *http.Request) {
	if !serviceToken(r, "NOTIFICATION_DEVELOPMENT_TOKEN") {
		problem(w, r, errAuth)
		return
	}
	id := r.PathValue("id")
	if !uuid(id) {
		problem(w, r, errInput)
		return
	}
	var employee string
	var hire *string
	err := a.db.QueryRow(r.Context(), `SELECT p.employee_id::text,p.hire_id::text FROM plan_reminders r JOIN plans p ON p.id=r.plan_id
 WHERE r.id=$1 AND p.status='active' AND r.cancelled_at IS NULL AND r.emitted_at IS NOT NULL
 AND (r.kind='overdue' OR r.deadline>clock_timestamp())`, id).Scan(&employee, &hire)
	valid := err == nil
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	if valid && hire != nil {
		current, lookupErr := a.currentHire(r.Context(), employee)
		err = lookupErr
		valid = current.Active && current.Hire == *hire
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	respond(w, 200, map[string]bool{"valid": valid})
}
