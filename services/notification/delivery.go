package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"idp-platform/kafkaconsumer"
	"log/slog"
	"math/rand/v2"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"
)

type mailEvent struct {
	ID          string `json:"event_id"`
	Correlation string `json:"correlation_id"`
	Type        string `json:"event_type"`
	Version     int    `json:"schema_version"`
	Payload     struct {
		Recipient string    `json:"recipient"`
		Subject   string    `json:"subject"`
		Body      string    `json:"body"`
		Expires   time.Time `json:"expires_at"`
	} `json:"payload"`
}

func applyMail(ctx context.Context, tx pgx.Tx, message kafka.Message) error {
	var event mailEvent
	if json.Unmarshal(message.Value, &event) != nil || event.Version != 1 || event.Type != "employee.auth_mail_requested.v1" || !validMailEvent(event) {
		return kafkaconsumer.ErrInvalid
	}
	tag, err := tx.Exec(ctx, "INSERT INTO processed_events(event_id) VALUES($1) ON CONFLICT DO NOTHING", event.ID)
	if err != nil || tag.RowsAffected() == 0 || !event.Payload.Expires.After(time.Now()) {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO delivery_jobs(event_id,correlation_id,recipient,subject,body,expires_at)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, event.ID, event.Correlation, event.Payload.Recipient, event.Payload.Subject, event.Payload.Body, event.Payload.Expires)
	return err
}

type deliveryPolicy struct {
	Attempts      int
	Base, Maximum time.Duration
}

func loadDeliveryPolicy() (deliveryPolicy, error) {
	p := deliveryPolicy{Attempts: 8, Base: 30 * time.Second, Maximum: 4 * time.Hour}
	if value := os.Getenv("SMTP_MAX_ATTEMPTS"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 20 {
			return p, errors.New("invalid SMTP_MAX_ATTEMPTS")
		}
		p.Attempts = n
	}
	for key, target := range map[string]*time.Duration{"SMTP_RETRY_BASE": &p.Base, "SMTP_RETRY_MAX": &p.Maximum} {
		if value := os.Getenv(key); value != "" {
			d, err := time.ParseDuration(value)
			if err != nil || d < time.Second || d > 24*time.Hour {
				return p, errors.New("invalid retry configuration")
			}
			*target = d
		}
	}
	if p.Base > p.Maximum {
		return p, errors.New("invalid SMTP retry range")
	}
	return p, nil
}

func delivery(ctx context.Context, db *pgxpool.Pool, policy deliveryPolicy) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		err := deliverOne(ctx, db, policy)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
			slog.Warn("Notification delivery worker unavailable")
		}
		if _, err = db.Exec(ctx, `UPDATE delivery_jobs SET status='failed',recipient=NULL,subject=NULL,body=NULL,error_code='EXPIRED',lease_id=NULL
 WHERE expires_at<=clock_timestamp() AND body IS NOT NULL AND (locked_until IS NULL OR locked_until<=clock_timestamp())`); err != nil && ctx.Err() == nil {
			slog.Warn("Notification delivery expiry unavailable")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func deliverOne(ctx context.Context, db *pgxpool.Pool, policy deliveryPolicy) error {
	var id, lease, subject, body string
	var to, employee, category, reminder *string
	var attempts int
	err := db.QueryRow(ctx, `WITH candidate AS (
 SELECT event_id FROM delivery_jobs WHERE expires_at>clock_timestamp() AND next_attempt_at<=clock_timestamp()
 AND (status='pending' OR status='processing' AND locked_until<clock_timestamp())
 ORDER BY next_attempt_at,event_id FOR UPDATE SKIP LOCKED LIMIT 1
 ), claimed AS (
 UPDATE delivery_jobs j SET status='processing',locked_until=clock_timestamp()+interval '45 seconds',
 lease_id=gen_random_uuid(),attempts=attempts+1 FROM candidate c WHERE j.event_id=c.event_id RETURNING j.*
 ) SELECT j.event_id::text,j.lease_id::text,j.recipient,j.subject,j.body,j.attempts,n.recipient_id::text,n.category,n.reminder_id::text
 FROM claimed j LEFT JOIN notifications n ON n.id=j.notification_id`).Scan(&id, &lease, &to, &subject, &body, &attempts, &employee, &category, &reminder)
	if err != nil {
		return err
	}
	code := ""
	if employee != nil {
		if reminder != nil {
			valid, e := reminderValid(ctx, *reminder)
			if e != nil {
				code = "SMTP_FAILURE"
			} else if !valid {
				code = "OBSOLETE"
			}
		}
		if code == "" {
			var allowed bool
			err = db.QueryRow(ctx, "SELECT coalesce((SELECT email FROM notification_settings WHERE recipient_id=$1 AND category=$2),false)", employee, category).Scan(&allowed)
			if err != nil {
				code = "SMTP_FAILURE"
			} else if !allowed {
				code = "DISABLED"
			}
		}
		if code == "" {
			contact, e := recipientFor(ctx, *employee)
			if e != nil {
				code = "SMTP_FAILURE"
			} else if !contact.Active || contact.Email == nil {
				code = "NO_CONTACT"
			} else {
				to = contact.Email
			}
		}
	}
	if code == "" {
		if to == nil {
			code = "NO_CONTACT"
		} else if err = sendMail(ctx, id, *to, subject, body); err != nil {
			code = "SMTP_FAILURE"
		}
	}
	if code == "" {
		_, err = db.Exec(ctx, `UPDATE delivery_jobs SET status='delivered',delivered_at=clock_timestamp(),recipient=NULL,subject=NULL,body=NULL,
  error_code=NULL,lease_id=NULL,locked_until=NULL WHERE event_id=$1 AND lease_id=$2`, id, lease)
	} else if code == "SMTP_FAILURE" && attempts < policy.Attempts {
		delay := min(policy.Maximum, policy.Base*time.Duration(1<<min(attempts-1, 12)))
		delay = min(policy.Maximum, delay+time.Duration(rand.Int64N(int64(delay/4))))
		_, err = db.Exec(ctx, `UPDATE delivery_jobs SET status='pending',error_code=$3,lease_id=NULL,locked_until=NULL,
  next_attempt_at=clock_timestamp()+make_interval(secs=>$4) WHERE event_id=$1 AND lease_id=$2`, id, lease, code, delay.Seconds())
	} else {
		// Retain failed regular content until expiry so an authorized retry is possible.
		_, err = db.Exec(ctx, `UPDATE delivery_jobs SET status='failed',error_code=$3,lease_id=NULL,locked_until=NULL,
  recipient=NULL,subject=CASE WHEN $3='SMTP_FAILURE' AND notification_id IS NOT NULL THEN subject END,
  body=CASE WHEN $3='SMTP_FAILURE' AND notification_id IS NOT NULL THEN body END WHERE event_id=$1 AND lease_id=$2`, id, lease, code)
	}
	return err
}
func sendMail(ctx context.Context, id, to, subject, body string) error {
	if strings.ContainsAny(to+subject, "\r\n") {
		return fmt.Errorf("invalid mail header")
	}
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if os.Getenv("SMTP_TLS") != "false" {
		if err = client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if username := os.Getenv("SMTP_USER"); username != "" {
		if err = client.Auth(smtp.PlainAuth("", username, os.Getenv("SMTP_PASSWORD"), host)); err != nil {
			return err
		}
	}
	from := os.Getenv("SMTP_FROM")
	if err = client.Mail(from); err != nil {
		return err
	}
	if err = client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s@idp.local>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, to, mime.QEncoding.Encode("utf-8", subject), id, body)
	if err != nil {
		_ = writer.Close()
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func validMailEvent(event mailEvent) bool {
	if !checkpointID(event.ID) || !checkpointID(event.Correlation) {
		return false
	}
	parsed, err := mail.ParseAddress(event.Payload.Recipient)
	return err == nil && parsed.Address == event.Payload.Recipient && len(event.Payload.Subject) <= 200 && !strings.ContainsAny(event.Payload.Subject, "\r\n") && len(event.Payload.Body) <= 8192 && !event.Payload.Expires.IsZero()
}
