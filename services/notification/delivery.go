package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
	"idp-platform/kafkaconsumer"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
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

func delivery(ctx context.Context, db *pgxpool.Pool) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		var id, to, subject, body string
		var attempts int
		err := db.QueryRow(ctx, `WITH candidate AS (
 SELECT event_id FROM delivery_jobs WHERE expires_at>now() AND next_attempt_at<=now()
 AND (status='pending' OR status='processing' AND locked_until<now())
 ORDER BY next_attempt_at FOR UPDATE SKIP LOCKED LIMIT 1
 ) UPDATE delivery_jobs j SET status='processing',locked_until=now()+interval '30 seconds',attempts=attempts+1
 FROM candidate c WHERE j.event_id=c.event_id RETURNING j.event_id::text,j.recipient,j.subject,j.body,j.attempts`).Scan(&id, &to, &subject, &body, &attempts)
		if err == nil {
			err = sendMail(ctx, id, to, subject, body)
			if err == nil {
				_, _ = db.Exec(ctx, "UPDATE delivery_jobs SET status='delivered',delivered_at=now(),recipient=NULL,subject=NULL,body=NULL,error_code=NULL WHERE event_id=$1", id)
			} else {
				status := "pending"
				if attempts >= 8 {
					status = "failed"
				}
				_, _ = db.Exec(ctx, "UPDATE delivery_jobs SET status=$2,error_code='SMTP_FAILURE',next_attempt_at=now()+$3*interval '1 second' WHERE event_id=$1", id, status, min(3600, 1<<min(attempts, 12)))
			}
		}
		_, _ = db.Exec(ctx, "UPDATE delivery_jobs SET status='failed',recipient=NULL,subject=NULL,body=NULL,error_code='EXPIRED' WHERE expires_at<now() AND body IS NOT NULL")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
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
