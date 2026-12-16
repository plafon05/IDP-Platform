package kafkaconsumer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"

	"github.com/jackc/pgx/v5"
)

var incidentPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,79}$`)
var idPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

// Operator is called only via the local service executable. Output deliberately
// contains operational metadata, even for a privileged caller.
func (s *Store) Operator(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && args[0] == "list" {
		var data json.RawMessage
		err := s.db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(to_jsonb(q) ORDER BY created_at DESC,id),'[]') FROM (
 SELECT id::text,consumer_group,topic,partition_id,message_offset,code,attempts,created_at,purge_at,
 request_action,generation,incident,last_replay_code,resolved_at,disposition FROM kafka_quarantine
 ORDER BY (resolved_at IS NULL) DESC,created_at DESC,id LIMIT 100) q`).Scan(&data)
		if err != nil {
			return errors.New("Kafka quarantine list unavailable")
		}
		return json.NewEncoder(out).Encode(data)
	}
	if len(args) != 3 || !idPattern.MatchString(args[1]) || !incidentPattern.MatchString(args[2]) {
		return errors.New("use kafka-quarantine list or kafka-quarantine retry|replace|retire-expired UUID INCIDENT")
	}
	action, id, incident := args[0], args[1], args[2]
	if action != "retry" && action != "replace" && action != "retire-expired" {
		return errors.New("unknown Kafka quarantine action")
	}
	var replacement body
	if action == "replace" {
		type inputRecord struct {
			Key   string
			Value json.RawMessage
		}
		var input struct {
			inputRecord
			Before []inputRecord
		}
		const limit = 1 << 20
		raw, err := io.ReadAll(io.LimitReader(in, limit+1))
		if err != nil || len(raw) > limit || json.Unmarshal(raw, &input) != nil || len(input.Value) == 0 || len(input.Before) > 20 {
			return errors.New("invalid replacement input")
		}
		replacement.record = record{[]byte(input.Key), input.Value}
		for _, previous := range input.Before {
			if len(previous.Value) == 0 {
				return errors.New("invalid prerequisite input")
			}
			replacement.Before = append(replacement.Before, record{[]byte(previous.Key), previous.Value})
		}
	}
	if action == "retire-expired" {
		action = "retire_expired"
	}
	if err := s.request(ctx, id, incident, action, replacement); err != nil {
		return err
	}
	_, err := io.WriteString(out, "Kafka quarantine request saved\n")
	return err
}

func (s *Store) request(ctx context.Context, id, incident, action string, replacement body) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return errors.New("Kafka quarantine unavailable")
	}
	defer tx.Rollback(ctx)
	var topic string
	var expired, hasOriginal bool
	err = tx.QueryRow(ctx, `SELECT topic,coalesce(purge_at<=clock_timestamp(),false),original IS NOT NULL
 FROM kafka_quarantine WHERE id=$1 AND resolved_at IS NULL AND request_action='' FOR UPDATE`, id).Scan(&topic, &expired, &hasOriginal)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("quarantine entry not pending or request already queued")
	}
	if err != nil {
		return errors.New("Kafka quarantine unavailable")
	}
	if expired && action != "retire_expired" || action == "retire_expired" && (!expired || topic != MailTopic) || action == "retry" && !hasOriginal {
		return errors.New("requested action is unavailable for this input")
	}
	var encoded []byte
	if action == "replace" {
		if topic == MailTopic && len(replacement.Before) > 0 {
			return errors.New("mail quarantine accepts only one replacement event")
		}
		encoded, err = s.encode(id, topic, replacement)
		if err != nil {
			return errors.New("cannot protect replacement input")
		}
	}
	_, err = tx.Exec(ctx, `UPDATE kafka_quarantine SET request_action=$2,generation=generation+1,incident=$3,replacement=$4
 WHERE id=$1`, id, action, incident, encoded)
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		return errors.New("Kafka quarantine request failed")
	}
	return nil
}
