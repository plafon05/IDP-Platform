package kafkaconsumer

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
)

func TestRetrySeparatesPermanentErrorsAndBoundsTemporaryErrors(t *testing.T) {
	stream := Stream{Policy: Policy{Attempts: 3, Initial: time.Millisecond, Maximum: 2 * time.Millisecond, Timeout: time.Second}}
	for _, scenario := range []struct {
		err      error
		attempts int
	}{
		{ErrInvalid, 1}, {errors.New("connection unavailable"), 3}, {errBlocked, 1}, {errUnreadable, 1}, {nil, 1},
	} {
		calls := 0
		err, attempts := stream.retry(context.Background(), func(context.Context) error { calls++; return scenario.err })
		if !errors.Is(err, scenario.err) || attempts != scenario.attempts || calls != attempts {
			t.Fatalf("retry(%v): %v, %d attempts, %d calls", scenario.err, err, attempts, calls)
		}
	}
}

func TestMailQuarantineEncryptsAndExpires(t *testing.T) {
	store, err := NewStore(nil, strings.Repeat("42", 32))
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	event := kafka.Message{Topic: MailTopic, Key: []byte("private-key"), Value: []byte(`{"payload":{"expires_at":"` + exp.Format(time.RFC3339Nano) + `","body":"secret-mail"}}`)}
	data, err := store.encode("first", MailTopic, body{record: record{event.Key, event.Value}})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("secret-mail")) || bytes.Contains(data, event.Key) {
		t.Fatal("mail body was stored in plaintext")
	}
	decoded, err := store.decode("first", MailTopic, data)
	if err != nil || !bytes.Equal(decoded.Key, event.Key) || !bytes.Equal(decoded.Value, event.Value) {
		t.Fatal("mail quarantine round trip failed")
	}
	if _, err = store.decode("other", MailTopic, data); err == nil {
		t.Fatal("accepted ciphertext for another record")
	}
	if when := expiry(event); when == nil || !when.Equal(exp) {
		t.Fatal("mail expiry was not preserved")
	}
	event.Time = time.Now().Add(-25 * time.Hour)
	if when := expiry(event); when == nil || !when.Before(time.Now()) {
		t.Fatal("retention limit was extended")
	}
	if expiry(kafka.Message{Topic: "talent.events.v1"}) != nil {
		t.Fatal("domain event has mail expiry")
	}
}

func TestEventVersionClassification(t *testing.T) {
	for _, kind := range []string{"talent.changed.v1", "talent.changed.v2", "talent.other.v3"} {
		if err := CheckVersion(kind, "talent.changed.v1", "talent.changed.v2"); err != nil {
			t.Fatal(err)
		}
	}
	if err := CheckVersion("talent.changed.v3", "talent.changed.v1", "talent.changed.v2"); !errors.Is(err, ErrInvalid) {
		t.Fatal("unsupported event version was silently ignored")
	}
}
