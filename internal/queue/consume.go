package queue

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Handler drains one migration (FR10 §3.2: load DB state, dispatch by
// current phase). It must be idempotent — duplicate wakeups are expected.
type Handler func(ctx context.Context, migrationID string) error

// Consume runs the wakeup consumer until ctx is done, redialling with
// backoff. Acknowledgement semantics (§3.2):
//   - malformed payload → reject to DLQ (poison; nothing in DB fixes it)
//   - well-formed → handler drains from DB state, then ack (even on handler
//     error: the DB recovery scheduler re-wakes, so acking can never strand
//     work, and processing errors never DLQ the wakeup)
func Consume(ctx context.Context, url string, logger *slog.Logger, handler Handler) {
	if url == "" {
		<-ctx.Done()
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	for ctx.Err() == nil {
		err := consumeOnce(ctx, url, logger, handler)
		if err != nil && ctx.Err() == nil {
			logger.Warn("queue consumer interrupted; redialling", "error", err)
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func consumeOnce(ctx context.Context, url string, logger *slog.Logger, handler Handler) error {
	conn, err := amqp.Dial(url)
	if err != nil {
		return fmt.Errorf("dial rabbitmq: %w", err)
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("open channel: %w", err)
	}
	defer ch.Close()
	if err := declareTopology(ch); err != nil {
		return err
	}
	// Prefetch 1: one drain at a time per consumer channel (the drain loop
	// is sequential per worker; claim leases bound cross-worker overlap).
	if err := ch.Qos(1, 0, false); err != nil {
		return fmt.Errorf("qos: %w", err)
	}
	msgs, err := ch.Consume(QueueName, "driveshift-worker", false, false, false, false, nil)
	if err != nil {
		return fmt.Errorf("consume: %w", err)
	}
	logger.Info("queue consumer started", "queue", QueueName)
	closed := conn.NotifyClose(make(chan *amqp.Error, 1))
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case cerr := <-closed:
			if cerr != nil {
				return fmt.Errorf("connection closed: %w", cerr)
			}
			return fmt.Errorf("connection closed")
		case msg, ok := <-msgs:
			if !ok {
				return fmt.Errorf("delivery channel closed")
			}
			w, valid := ParseWakeup(msg.Body)
			if !valid {
				logger.Warn("poison wakeup rejected to DLQ", "bodyBytes", len(msg.Body))
				_ = msg.Nack(false, false) // DLQ via dead-letter routing
				continue
			}
			if err := handler(ctx, w.MigrationID); err != nil && ctx.Err() == nil {
				logger.Warn("migration drain failed; recovery scheduler will re-wake",
					"migrationId", w.MigrationID, "error", err)
			}
			_ = msg.Ack(false)
		}
	}
}

// Ping reports broker reachability for /health/ready (FR10 §3.5).
func Ping(url string) error {
	if url == "" {
		return nil
	}
	conn, err := amqp.Dial(url)
	if err != nil {
		return err
	}
	return conn.Close()
}

// Depth samples the jobs-queue depth for metrics (FR17 §3.3). Best-effort:
// any failure returns an error and callers drop the sample.
func Depth(url string) (int, error) {
	conn, err := amqp.Dial(url)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return 0, err
	}
	defer ch.Close()
	q, err := ch.QueueDeclarePassive(QueueName, true, false, false, false, nil)
	if err != nil {
		return 0, err
	}
	return q.Messages, nil
}
