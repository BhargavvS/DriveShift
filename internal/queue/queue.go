// Package queue implements the FR10 RabbitMQ wakeup topology: a
// transactional outbox publisher (in the API process) and the worker-side
// consumer. PostgreSQL is the authority — messages are hints carrying IDs
// only (D-10), duplicates and out-of-phase wakeups are no-ops, and the DB
// recovery scheduler re-wakes any migration whose wakeup was lost (§3.4),
// so stopping RabbitMQ stalls wakeups but can never lose work (E2).
package queue

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	QueueName = "migration.jobs"
	DLQName   = "migration.jobs.dlq"

	wakeupEventType  = "migration.work_requested"
	publisherBatch   = 20
	publisherMaxFail = 20
	stalePublishing  = 30 * time.Second
)

// Wakeup is the FR10 message format: IDs only, never file data or tokens.
type Wakeup struct {
	EventID     string `json:"eventId"`
	EventType   string `json:"eventType"`
	MigrationID string `json:"migrationId"`
}

// ParseWakeup validates one delivery body. Malformed JSON or a missing
// migration ID is poison → DLQ (FR10 E6); a well-formed wakeup for a
// nonexistent/terminal migration is acked & discarded downstream.
func ParseWakeup(body []byte) (Wakeup, bool) {
	var w Wakeup
	if err := json.Unmarshal(body, &w); err != nil || w.MigrationID == "" {
		return Wakeup{}, false
	}
	return w, true
}

func declareTopology(ch *amqp.Channel) error {
	if _, err := ch.QueueDeclare(DLQName, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare dlq: %w", err)
	}
	args := amqp.Table{
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": DLQName,
	}
	if _, err := ch.QueueDeclare(QueueName, true, false, false, false, args); err != nil {
		return fmt.Errorf("declare queue: %w", err)
	}
	return nil
}

// Publisher drains migration_outbox to RabbitMQ with publisher confirms.
// E1: a crash after confirm but before marking PUBLISHED re-publishes —
// duplicates are safe because the worker dedupes by DB state.
type Publisher struct {
	Pool     *pgxpool.Pool
	URL      string
	Interval time.Duration
	Logger   *slog.Logger

	conn *amqp.Connection
	ch   *amqp.Channel
}

func (p *Publisher) interval() time.Duration {
	if p.Interval > 0 {
		return p.Interval
	}
	return time.Second
}

func (p *Publisher) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.Default()
}

// Run polls the outbox until ctx is done. With an empty URL it idles
// (DB polling by workers still completes jobs, just with slower wakeups).
func (p *Publisher) Run(ctx context.Context) {
	if p.URL == "" {
		p.logger().Warn("outbox publisher disabled: RABBITMQ_URL unset (workers will poll the DB)")
		<-ctx.Done()
		return
	}
	ticker := time.NewTicker(p.interval())
	defer ticker.Stop()
	p.logger().Info("outbox publisher started", "queue", QueueName)
	for {
		select {
		case <-ctx.Done():
			p.closeConn()
			p.logger().Info("outbox publisher stopped")
			return
		case <-ticker.C:
			if err := p.poll(ctx); err != nil {
				p.logger().Warn("outbox poll failed", "error", err)
				p.closeConn()
			}
		}
	}
}

func (p *Publisher) closeConn() {
	if p.ch != nil {
		_ = p.ch.Close()
		p.ch = nil
	}
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
}

func (p *Publisher) channel() (*amqp.Channel, error) {
	if p.ch != nil && !p.ch.IsClosed() {
		return p.ch, nil
	}
	p.closeConn()
	conn, err := amqp.Dial(p.URL)
	if err != nil {
		return nil, fmt.Errorf("dial rabbitmq: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("open channel: %w", err)
	}
	if err := declareTopology(ch); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, err
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		_ = conn.Close()
		return nil, fmt.Errorf("confirm mode: %w", err)
	}
	p.conn, p.ch = conn, ch
	return ch, nil
}

type outboxRow struct {
	ID          string
	MigrationID string
	EventType   string
}

func (p *Publisher) poll(ctx context.Context) error {
	ch, err := p.channel()
	if err != nil {
		return err
	}
	rows, err := p.Pool.Query(ctx, `
		WITH claimed AS (
			SELECT id FROM migration_outbox
			WHERE (status='PENDING' AND next_attempt_at <= now())
			   OR (status='PUBLISHING' AND updated_at < now() - $1::interval)
			ORDER BY created_at LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		UPDATE migration_outbox o SET status='PUBLISHING', updated_at=now()
		FROM claimed WHERE o.id = claimed.id
		RETURNING o.id::text, o.aggregate_id::text, o.event_type`,
		stalePublishing.String(), publisherBatch)
	if err != nil {
		return err
	}
	var claimed []outboxRow
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.ID, &r.MigrationID, &r.EventType); err != nil {
			rows.Close()
			return err
		}
		claimed = append(claimed, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	for _, r := range claimed {
		body, _ := json.Marshal(Wakeup{EventID: r.ID, EventType: wakeupEventType, MigrationID: r.MigrationID})
		msg := amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Body:         body,
		}
		confirmed, perr := ch.PublishWithDeferredConfirm("", QueueName, false, false, msg)
		acked := false
		if perr == nil {
			ack, werr := confirmed.WaitContext(ctx)
			acked = werr == nil && ack
			if werr != nil {
				perr = werr
			}
		}
		if acked {
			if _, err := p.Pool.Exec(ctx, `
				UPDATE migration_outbox SET status='PUBLISHED', published_at=now(), updated_at=now()
				WHERE id=$1 AND status='PUBLISHING'`, r.ID); err != nil {
				return err
			}
			continue
		}
		p.logger().Warn("outbox publish failed", "outboxId", r.ID, "error", perr)
		if _, err := p.Pool.Exec(ctx, `
			UPDATE migration_outbox SET
				status = CASE WHEN attempt_count + 1 >= $3 THEN 'FAILED' ELSE 'PENDING' END,
				attempt_count = attempt_count + 1,
				next_attempt_at = now() + make_interval(secs => LEAST(60, 1 << LEAST(attempt_count, 6))),
				last_error = $2, updated_at=now()
			WHERE id=$1 AND status='PUBLISHING'`, r.ID, fmt.Sprint(perr), publisherMaxFail); err != nil {
			return err
		}
		if perr != nil {
			// Connection likely dead: stop the batch, redial next poll.
			p.closeConn()
			return perr
		}
	}
	return nil
}
