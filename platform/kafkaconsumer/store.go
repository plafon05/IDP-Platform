package kafkaconsumer

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/segmentio/kafka-go"
)

var errBlocked = errors.New("Kafka group has unresolved quarantine")

type failure struct {
	Code     string
	Attempts int
}

func lock(ctx context.Context, tx pgx.Tx, group string) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "kafka-consumer:"+group)
	return err
}

// persist serializes the gate, business effects and the durable offset watermark.
func (s *Store) persist(ctx context.Context, group string, message kafka.Message, apply Handler, problem *failure) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lock(ctx, tx, group); err != nil {
		return err
	}
	var previous int64
	err = tx.QueryRow(ctx, `SELECT last_offset FROM kafka_consumer_progress
 WHERE consumer_group=$1 AND topic=$2 AND partition_id=$3`, group, message.Topic, message.Partition).Scan(&previous)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && previous >= message.Offset {
		return nil
	}
	var blocked bool
	err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM kafka_quarantine WHERE consumer_group=$1 AND resolved_at IS NULL)", group).Scan(&blocked)
	if err != nil {
		return err
	}
	if blocked {
		return errBlocked
	}
	if problem == nil {
		err = apply(ctx, tx, message)
	} else {
		err = s.quarantine(ctx, tx, group, message, *problem)
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO kafka_consumer_progress(consumer_group,topic,partition_id,last_offset)
 VALUES($1,$2,$3,$4) ON CONFLICT(consumer_group,topic,partition_id) DO UPDATE SET last_offset=excluded.last_offset`,
		group, message.Topic, message.Partition, message.Offset)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) quarantine(ctx context.Context, tx pgx.Tx, group string, msg kafka.Message, problem failure) error {
	id, err := newID()
	if err != nil {
		return err
	}
	payload, err := s.encode(id, msg.Topic, body{record: record{msg.Key, msg.Value}})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO kafka_quarantine(id,consumer_group,topic,partition_id,message_offset,code,attempts,original,purge_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,CASE WHEN $9::timestamptz<=clock_timestamp() THEN NULL ELSE $8::bytea END,$9)`,
		id, group, msg.Topic, msg.Partition, msg.Offset, problem.Code, problem.Attempts, payload, expiry(msg))
	return err
}

type pending struct {
	ID, Action string
	Generation int64
}

func (s *Store) head(ctx context.Context, group string) (pending, error) {
	var p pending
	_, err := s.db.Exec(ctx, `UPDATE kafka_quarantine SET original=NULL,replacement=NULL
 WHERE consumer_group=$1 AND purge_at<=clock_timestamp() AND (original IS NOT NULL OR replacement IS NOT NULL)`, group)
	if err != nil {
		return p, err
	}
	err = s.db.QueryRow(ctx, `SELECT id::text,request_action,generation FROM kafka_quarantine
 WHERE consumer_group=$1 AND resolved_at IS NULL`, group).Scan(&p.ID, &p.Action, &p.Generation)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return p, err
}

var errUnreadable = errors.New("stored Kafka input unavailable")

func (s *Store) recover(ctx context.Context, group string, p pending, apply Handler) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err = lock(ctx, tx, group); err != nil {
		return err
	}
	var msg kafka.Message
	var data []byte
	var expired bool
	err = tx.QueryRow(ctx, `SELECT topic,partition_id,message_offset,CASE request_action WHEN 'replace' THEN replacement ELSE original END,
 coalesce(purge_at<=clock_timestamp(),false) FROM kafka_quarantine
 WHERE id=$1 AND consumer_group=$2 AND generation=$3 AND request_action=$4 AND resolved_at IS NULL FOR UPDATE`,
		p.ID, group, p.Generation, p.Action).Scan(&msg.Topic, &msg.Partition, &msg.Offset, &data, &expired)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if p.Action != "retire_expired" {
		if expired {
			return errUnreadable
		}
		input, err := s.decode(p.ID, msg.Topic, data)
		if err != nil {
			return errUnreadable
		}
		for _, prerequisite := range input.Before {
			msg.Key, msg.Value = prerequisite.Key, prerequisite.Value
			if err = apply(ctx, tx, msg); err != nil {
				return err
			}
		}
		msg.Key, msg.Value = input.Key, input.Value
		if err = apply(ctx, tx, msg); err != nil {
			return err
		}
	} else if msg.Topic != MailTopic || !expired {
		return ErrInvalid
	}
	_, err = tx.Exec(ctx, `UPDATE kafka_quarantine SET resolved_at=clock_timestamp(),disposition=request_action,
 request_action='',original=NULL,replacement=NULL WHERE id=$1`, p.ID)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Store) rejectReplay(ctx context.Context, p pending, code string) error {
	_, err := s.db.Exec(ctx, `UPDATE kafka_quarantine SET request_action='',replacement=NULL,last_replay_code=$3
 WHERE id=$1 AND generation=$2 AND resolved_at IS NULL`, p.ID, p.Generation, code)
	return err
}

func (s *Store) Clear(ctx context.Context, group string) bool {
	var ok bool
	err := s.db.QueryRow(ctx, "SELECT NOT EXISTS(SELECT 1 FROM kafka_quarantine WHERE consumer_group=$1 AND resolved_at IS NULL)", group).Scan(&ok)
	return err == nil && ok
}
