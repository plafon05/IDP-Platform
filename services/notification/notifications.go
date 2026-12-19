package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
	"idp-platform/kafkaconsumer"
)

var internalClient = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type notificationRecipient struct {
	Active  bool    `json:"active"`
	Email   *string `json:"email"`
	Manager *string `json:"manager_id"`
}

func recipientFor(ctx context.Context, employee string) (notificationRecipient, error) {
	var recipient notificationRecipient
	request, err := http.NewRequestWithContext(ctx, "GET", "http://employee:8080/internal/v1/notification/recipient/"+employee, nil)
	if err != nil {
		return recipient, err
	}
	request.Header.Set("X-Service-Token", os.Getenv("NOTIFICATION_EMPLOYEE_TOKEN"))
	response, err := internalClient.Do(request)
	if err != nil {
		return recipient, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return recipient, errors.New("Employee notification recipient unavailable")
	}
	err = json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&recipient)
	if err == nil && recipient.Manager != nil && !checkpointID(*recipient.Manager) {
		return recipient, errors.New("invalid notification recipient")
	}
	return recipient, err
}

func reminderValid(ctx context.Context, id string) (bool, error) {
	request, err := http.NewRequestWithContext(ctx, "GET", "http://development-plan:8080/internal/v1/reminders/"+id+"/valid", nil)
	if err != nil {
		return false, err
	}
	request.Header.Set("X-Service-Token", os.Getenv("NOTIFICATION_DEVELOPMENT_TOKEN"))
	response, err := internalClient.Do(request)
	if err != nil {
		return false, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, errors.New("Development reminder unavailable")
	}
	var result struct {
		Valid *bool `json:"valid"`
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result); err != nil {
		return false, err
	}
	if result.Valid == nil {
		return false, errors.New("invalid reminder status")
	}
	return *result.Valid, nil
}

type noticeEvent struct {
	ID          string          `json:"event_id"`
	Type        string          `json:"event_type"`
	Schema      int             `json:"schema_version"`
	Aggregate   string          `json:"aggregate_id"`
	Correlation string          `json:"correlation_id"`
	Payload     json.RawMessage `json:"payload"`
}

type notificationSpec struct {
	category, kind, title string
	toEmployee, toManager bool
}

func (a noticeEvent) spec(action, taskStatus string, plan bool) notificationSpec {
	switch a.Type {
	case "development.plan_updated.v1", "development.adaptation_updated.v1":
		switch action {
		case "assign":
			return notificationSpec{"plans", "assigned", "Назначен индивидуальный план развития", true, false}
		case "complete":
			return notificationSpec{"plan_status", "completed", "План завершён", true, false}
		case "cancel":
			return notificationSpec{"plan_status", "cancelled", "План отменён", true, false}
		case "submit":
			if taskStatus == "on_review" {
				return notificationSpec{"review", "review_requested", "Задание ожидает проверки", false, true}
			}
		case "review":
			if taskStatus == "completed" {
				return notificationSpec{"review", "review_accepted", "Результат задания подтверждён", true, false}
			}
			if taskStatus == "in_progress" {
				return notificationSpec{"review", "review_returned", "Задание возвращено на доработку", true, false}
			}
		}
	case "development.adaptation_template_missing.v1":
		return notificationSpec{"plans", "adaptation_template_missing", "Для нового сотрудника не найден шаблон адаптации", false, false}
	case "development.adaptation_assigned.v1":
		return notificationSpec{"plans", "adaptation_assigned", "Назначен персональный план адаптации", true, true}
	case "development.adaptation_completed.v1":
		return notificationSpec{"plan_status", "completed", "Персональный план адаптации завершён", true, false}
	case "development.adaptation_cancelled.v1":
		return notificationSpec{"plan_status", "cancelled", "Персональный план адаптации отменён", true, false}
	case "development.checkpoint_reached.v1":
		return notificationSpec{"checkpoints", "checkpoint", "Достигнута контрольная точка", true, true}
	case "development.deadline_reminder_due.v1":
		return notificationSpec{"deadlines", "deadline_due", "Приближается срок выполнения", true, true}
	case "development.deadline_overdue.v1":
		return notificationSpec{"deadlines", "deadline_overdue", "Срок выполнения истёк", true, true}
	case "talent.competency_level_changed.v1", "talent.competency_level_changed.v2":
		return notificationSpec{"assessments", "assessment_final", "Установлена окончательная оценка компетенции", true, plan}
	case "talent.competency_level_pending.v1", "talent.competency_level_pending.v2":
		return notificationSpec{"assessments", "assessment_pending", "Оценка компетенции ожидает подтверждения", true, true}
	case "talent.competency_level_rejected.v1":
		return notificationSpec{"assessments", "assessment_rejected", "Предварительная оценка отклонена", true, false}
	case "talent.competency_rule_rejected.v1":
		return notificationSpec{"assessments", "assessment_rule_rejected", "Правило изменения компетенции требует внимания", false, true}
	}
	return notificationSpec{}
}

func adaptationAdmins(ctx context.Context, correlation string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://employee:8080/internal/v1/notification/adaptation-admins", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Service-Token", os.Getenv("NOTIFICATION_EMPLOYEE_TOKEN"))
	req.Header.Set("X-Request-ID", correlation)
	res, err := internalClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("Employee adaptation administrators unavailable")
	}
	var ids []string
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&ids); err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !checkpointID(id) {
			return nil, errors.New("invalid adaptation administrator")
		}
	}
	return ids, nil
}

func applyNotice(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	var event noticeEvent
	if json.Unmarshal(message.Value, &event) != nil || event.Type == "" {
		return kafkaconsumer.ErrInvalid
	}
	var payload struct {
		Employee   string  `json:"employee_id"`
		Hire       string  `json:"hire_id"`
		Plan       *string `json:"plan_id"`
		Adaptation *string `json:"adaptation_id"`
		Reminder   *string `json:"reminder_id"`
		Action     string  `json:"action"`
		TaskStatus string  `json:"task_status"`
	}
	specWithoutPayload := event.spec("assign", "", false)
	if specWithoutPayload.kind == "" {
		return kafkaconsumer.CheckVersion(event.Type,
			"development.plan_updated.v1", "development.adaptation_template_missing.v1", "development.adaptation_updated.v1", "development.adaptation_assigned.v1", "development.adaptation_completed.v1", "development.adaptation_cancelled.v1",
			"development.checkpoint_reached.v1", "development.deadline_reminder_due.v1", "development.deadline_overdue.v1", "talent.competency_level_changed.v1",
			"talent.competency_level_changed.v2", "talent.competency_level_pending.v1", "talent.competency_level_pending.v2", "talent.competency_level_rejected.v1", "talent.competency_rule_rejected.v1")
	}
	if json.Unmarshal(event.Payload, &payload) != nil || !checkpointID(event.ID) || !checkpointID(event.Aggregate) || !checkpointID(event.Correlation) ||
		event.Aggregate != string(message.Key) || event.Schema != 1 || !checkpointID(payload.Employee) {
		return kafkaconsumer.ErrInvalid
	}
	missingTemplate := event.Type == "development.adaptation_template_missing.v1"
	if missingTemplate && payload.Hire != event.Aggregate {
		return kafkaconsumer.ErrInvalid
	}
	if payload.Plan == nil {
		payload.Plan = payload.Adaptation
	}
	if payload.Plan != nil && !checkpointID(*payload.Plan) || strings.HasPrefix(event.Type, "development.") && payload.Plan == nil && !missingTemplate ||
		payload.Reminder != nil && !checkpointID(*payload.Reminder) {
		return kafkaconsumer.ErrInvalid
	}
	spec := event.spec(payload.Action, payload.TaskStatus, payload.Plan != nil)
	if spec.kind == "" {
		return nil
	}
	if spec.category == "deadlines" {
		var object struct {
			Type string `json:"object_type"`
		}
		if json.Unmarshal(event.Payload, &object) != nil || object.Type != "task" && object.Type != "stage" {
			return kafkaconsumer.ErrInvalid
		}
		if object.Type == "stage" {
			if spec.kind == "deadline_due" {
				spec.title = "Приближается срок этапа"
			} else {
				spec.title = "Срок этапа истёк"
			}
		} else if spec.kind == "deadline_due" {
			spec.title = "Приближается срок задания"
		} else {
			spec.title = "Срок задания истёк"
		}
	}
	if event.Type == "development.checkpoint_reached.v1" {
		if err := applyCheckpoint(ctx, tx, message); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, "INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT DO NOTHING", event.ID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if spec.category == "deadlines" {
		if payload.Reminder == nil {
			return kafkaconsumer.ErrInvalid
		}
		valid, err := reminderValid(ctx, *payload.Reminder)
		if err != nil || !valid {
			return err
		}
	}
	if missingTemplate {
		recipients, err := adaptationAdmins(ctx, event.Correlation)
		if err != nil {
			return err
		}
		for _, recipient := range recipients {
			if err = createNotice(ctx, tx, event, spec, recipient, nil, nil); err != nil {
				return err
			}
		}
		return nil
	}
	scope, err := recipientFor(ctx, payload.Employee)
	if err != nil {
		return err
	}
	var recipients []string
	if spec.toEmployee && scope.Active {
		recipients = append(recipients, payload.Employee)
	}
	if spec.toManager && scope.Manager != nil && *scope.Manager != payload.Employee {
		recipients = append(recipients, *scope.Manager)
	}
	sort.Strings(recipients)
	for _, recipient := range recipients {
		if err = createNotice(ctx, tx, event, spec, recipient, payload.Plan, payload.Reminder); err != nil {
			return err
		}
	}
	return nil
}

func mandatoryInApp(category string) bool {
	return category != "assessments" && category != "plan_status"
}

func createNotice(ctx context.Context, tx pgx.Tx, event noticeEvent, spec notificationSpec, recipient string, plan, reminder *string) error {
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "notifications:"+recipient); err != nil {
		return err
	}
	var inApp, email bool
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT in_app FROM notification_settings WHERE recipient_id=$1 AND category=$2),true),
 coalesce((SELECT email FROM notification_settings WHERE recipient_id=$1 AND category=$2),false)`, recipient, spec.category).Scan(&inApp, &email)
	if err != nil {
		return err
	}
	inApp = inApp || mandatoryInApp(spec.category)
	if !inApp && !email {
		return nil
	}
	var id int64
	err = tx.QueryRow(ctx, `INSERT INTO notifications(event_id,recipient_id,category,kind,title,plan_id,reminder_id,visible)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING RETURNING id`, event.ID, recipient, spec.category, spec.kind, spec.title, plan, reminder, inApp).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if email {
		_, err = tx.Exec(ctx, `INSERT INTO delivery_jobs(event_id,correlation_id,subject,body,expires_at,notification_id)
 VALUES(gen_random_uuid(),$1,$2,$3,$4,$5)`, event.Correlation, spec.title, spec.title+". Подробности доступны в IDP Platform.", time.Now().Add(72*time.Hour), id)
		if err != nil {
			return err
		}
	}
	if inApp {
		_, err = tx.Exec(ctx, "SELECT pg_notify('user_notifications',$1)", recipient)
	}
	return err
}
