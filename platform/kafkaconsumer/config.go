// Package kafkaconsumer owns Kafka delivery, local quarantine and replay.
// Service handlers own validation and business effects in the supplied transaction.
package kafkaconsumer

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
)

var ErrInvalid = errors.New("invalid Kafka message")

type Policy struct {
	Attempts                            int
	Initial, Maximum, Cooldown, Timeout time.Duration
}

func ConfiguredPolicy() (Policy, error) {
	p := Policy{Attempts: 4, Initial: time.Second, Maximum: 15 * time.Second, Cooldown: 30 * time.Second, Timeout: 8 * time.Second}
	if value := os.Getenv("KAFKA_CONSUMER_ATTEMPTS"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 20 {
			return p, errors.New("invalid Kafka consumer attempt limit")
		}
		p.Attempts = n
	}
	for _, setting := range []struct {
		name  string
		value *time.Duration
	}{
		{"KAFKA_CONSUMER_BACKOFF", &p.Initial}, {"KAFKA_CONSUMER_MAX_BACKOFF", &p.Maximum},
		{"KAFKA_CONSUMER_COOLDOWN", &p.Cooldown}, {"KAFKA_CONSUMER_TIMEOUT", &p.Timeout},
	} {
		if value := os.Getenv(setting.name); value != "" {
			duration, err := time.ParseDuration(value)
			if err != nil || duration < 10*time.Millisecond || duration > 10*time.Minute {
				return p, errors.New("invalid " + setting.name)
			}
			*setting.value = duration
		}
	}
	if p.Initial > p.Maximum {
		return p, errors.New("Kafka consumer backoff exceeds maximum")
	}
	return p, nil
}

const MailTopic = "employee.auth-mail"

type Store struct {
	db   *pgxpool.Pool
	mail cipher.AEAD
}

func NewStore(db *pgxpool.Pool, mailKey string) (*Store, error) {
	store := &Store{db: db}
	if mailKey == "" {
		return store, nil
	}
	key, err := hex.DecodeString(mailKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid Kafka mail quarantine key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	store.mail, err = cipher.NewGCMWithRandomNonce(block)
	return store, err
}

type Handler func(context.Context, pgx.Tx, kafka.Message) error

type record struct {
	Key   []byte
	Value []byte
}

type body struct {
	record
	Before []record `json:",omitempty"`
}

// Each encrypted payload is bound to its immutable database row.
func (s *Store) encode(id, topic string, input body) ([]byte, error) {
	data, err := json.Marshal(input)
	if err != nil || topic != MailTopic {
		return data, err
	}
	if s.mail == nil {
		return nil, errors.New("Kafka mail quarantine key missing")
	}
	return s.mail.Seal(nil, nil, data, []byte(id)), nil
}

func (s *Store) decode(id, topic string, data []byte) (body, error) {
	var result body
	if len(data) == 0 {
		return result, errors.New("quarantined input expired")
	}
	if topic == MailTopic {
		if s.mail == nil {
			return result, errors.New("Kafka mail quarantine key missing")
		}
		decoded, err := s.mail.Open(nil, nil, data, []byte(id))
		if err != nil {
			return result, errors.New("cannot decrypt quarantined input")
		}
		data = decoded
	}
	err := json.Unmarshal(data, &result)
	return result, err
}

func expiry(msg kafka.Message) *time.Time {
	if msg.Topic != MailTopic {
		return nil
	}
	now := time.Now().UTC()
	expires := now.Add(24 * time.Hour)
	// Broker timestamps may reduce retention and never extend it.
	if !msg.Time.IsZero() && msg.Time.Add(24*time.Hour).Before(expires) {
		expires = msg.Time.Add(24 * time.Hour)
	}
	var envelope struct {
		Payload struct {
			Expires time.Time `json:"expires_at"`
		} `json:"payload"`
	}
	if json.Unmarshal(msg.Value, &envelope) == nil && !envelope.Payload.Expires.IsZero() && envelope.Payload.Expires.Before(expires) {
		expires = envelope.Payload.Expires
	}
	return &expires
}

// CheckVersion validates versions of subscribed event families without rejecting
// unrelated events on a producer-owned topic.
func CheckVersion(kind string, supported ...string) error {
	family := typeFamily(kind)
	unsupported := false
	for _, name := range supported {
		if kind == name {
			return nil
		}
		unsupported = unsupported || family == typeFamily(name)
	}
	if unsupported {
		return ErrInvalid
	}
	return nil
}

func typeFamily(name string) string {
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '.' && i+2 < len(name) && name[i+1] == 'v' {
			if _, err := strconv.ParseUint(name[i+2:], 10, 32); err == nil {
				return name[:i]
			}
		}
	}
	return name
}

func newID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6] = id[6]&0xf | 0x40
	id[8] = id[8]&0x3f | 0x80
	value := hex.EncodeToString(id[:])
	return value[:8] + "-" + value[8:12] + "-" + value[12:16] + "-" + value[16:20] + "-" + value[20:], nil
}
