package kafkaconsumer

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/segmentio/kafka-go"
)

type Stream struct {
	Store  *Store
	Policy Policy
	Reader kafka.ReaderConfig
	Apply  Handler
	ready  atomic.Bool
}

func (s *Stream) Ready(ctx context.Context) bool {
	return s.ready.Load() && s.Store.Clear(ctx, s.Reader.GroupID)
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (s *Stream) retry(ctx context.Context, action func(context.Context) error) (error, int) {
	delay := s.Policy.Initial
	for attempt := 1; ; attempt++ {
		operation, cancel := context.WithTimeout(ctx, s.Policy.Timeout)
		err := action(operation)
		cancel()
		if err == nil || errors.Is(err, ErrInvalid) || errors.Is(err, errBlocked) || errors.Is(err, errUnreadable) ||
			attempt >= s.Policy.Attempts || ctx.Err() != nil {
			return err, attempt
		}
		s.ready.Store(false)
		if !wait(ctx, delay) {
			return ctx.Err(), attempt
		}
		delay = min(s.Policy.Maximum, delay*2)
	}
}

func reason(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "invalid_message"
	case errors.Is(err, errUnreadable):
		return "input_unavailable"
	default:
		return "retry_exhausted"
	}
}

func (s *Stream) Run(ctx context.Context) {
	config := s.Reader
	config.CommitInterval = 0
	for ctx.Err() == nil {
		reader := kafka.NewReader(config)
		delay := s.read(ctx, reader)
		s.ready.Store(false)
		if err := reader.Close(); err != nil && ctx.Err() == nil {
			slog.Warn("Kafka consumer close failed", "group", config.GroupID)
		}
		wait(ctx, delay)
	}
}

func (s *Stream) read(ctx context.Context, reader *kafka.Reader) time.Duration {
	config := s.Reader
	for ctx.Err() == nil {
		var head pending
		err, _ := s.retry(ctx, func(operation context.Context) error {
			var err error
			head, err = s.Store.head(operation, config.GroupID)
			return err
		})
		if err != nil {
			slog.Warn("Kafka consumer storage unavailable", "group", config.GroupID)
			return s.Policy.Cooldown
		}
		if head.ID != "" {
			s.ready.Store(false)
			if head.Action != "" {
				err, _ = s.retry(ctx, func(operation context.Context) error {
					return s.Store.recover(operation, config.GroupID, head, s.Apply)
				})
				if ctx.Err() != nil {
					break
				}
				if err != nil {
					code := reason(err)
					err, _ = s.retry(ctx, func(operation context.Context) error { return s.Store.rejectReplay(operation, head, code) })
					if err != nil {
						return s.Policy.Cooldown
					}
					slog.Warn("Kafka quarantine replay failed", "group", config.GroupID, "id", head.ID, "code", code)
				} else {
					slog.Info("Kafka quarantine resolved", "group", config.GroupID, "id", head.ID)
				}
			}
			wait(ctx, s.Policy.Initial)
			continue
		}

		// An idle partition is healthy only if the broker still answers metadata.
		fetch, cancel := context.WithTimeout(ctx, 2*time.Second)
		message, err := reader.FetchMessage(fetch)
		cancel()
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			healthy := s.probe(ctx)
			s.ready.Store(healthy)
			if !healthy {
				return s.Policy.Cooldown
			}
			continue
		}
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Kafka consumer fetch failed", "group", config.GroupID)
			}
			return s.Policy.Cooldown
		}
		err, attempts := s.retry(ctx, func(operation context.Context) error {
			return s.Store.persist(operation, config.GroupID, message, s.Apply, nil)
		})
		if ctx.Err() != nil {
			break
		}
		if errors.Is(err, errBlocked) {
			return 0
		} // Close the reader with this message uncommitted.
		if err != nil {
			s.ready.Store(false)
			issue := failure{Code: reason(err), Attempts: attempts}
			err, _ = s.retry(ctx, func(operation context.Context) error {
				return s.Store.persist(operation, config.GroupID, message, s.Apply, &issue)
			})
			if errors.Is(err, errBlocked) {
				return 0
			}
			if err != nil {
				slog.Warn("Kafka quarantine storage unavailable", "group", config.GroupID)
				return s.Policy.Cooldown
			}
			slog.Warn("Kafka message quarantined", "group", config.GroupID, "topic", message.Topic,
				"partition", message.Partition, "offset", message.Offset, "code", issue.Code)
		}
		err, _ = s.retry(ctx, func(operation context.Context) error { return reader.CommitMessages(operation, message) })
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn("Kafka consumer offset commit failed", "group", config.GroupID)
			}
			return s.Policy.Cooldown
		}
		s.ready.Store(true) // Ready also queries the persisted gate.
	}
	return 0
}

func (s *Stream) probe(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, s.Policy.Timeout)
	defer cancel()
	for _, broker := range s.Reader.Brokers {
		if _, err := s.Reader.Dialer.LookupPartitions(ctx, "tcp", broker, s.Reader.Topic); err == nil {
			return true
		}
	}
	return false
}
