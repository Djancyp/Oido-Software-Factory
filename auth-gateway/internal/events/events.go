// Package events publishes GitHub webhook events to RabbitMQ
// (docs/architecture/github-issues.md ADR-I01).
//
// Topology: durable topic exchange "github"; routing key "<event>.<action>"
// (e.g. "issues.opened", "label.deleted"); persistent messages, MessageId =
// X-GitHub-Delivery. Consumers own their queues and bindings.
package events

import (
	"context"
	"errors"
	"fmt"
	"sync"

	amqp "github.com/rabbitmq/amqp091-go"
)

const Exchange = "github"

// Publisher keeps one confirm-mode channel, redialled after any failure.
// Publishes are serialised: webhook volume is low, and it lets a
// basic.return be matched to the publish that caused it.
type Publisher struct {
	URL string

	mu      sync.Mutex
	conn    *amqp.Connection
	ch      *amqp.Channel
	returns chan amqp.Return
}

// Publish returns nil only once the broker has confirmed the message AND
// routed it to at least one queue (mandatory), so a webhook is acknowledged
// to GitHub only when a consumer queue durably holds it.
func (p *Publisher) Publish(ctx context.Context, key string, msg amqp.Publishing) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.connect(); err != nil {
		return err
	}
	msg.DeliveryMode = amqp.Persistent
	dc, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, Exchange, key, true, false, msg)
	if err != nil {
		p.reset()
		return err
	}
	acked, err := dc.WaitContext(ctx)
	if err != nil {
		p.reset() // confirm state unknown: start clean
		return err
	}
	// The broker sends basic.return before the ack for the same message, and
	// the client dispatches frames in order, so it's buffered by now.
	select {
	case r := <-p.returns:
		return fmt.Errorf("events: %s unroutable: %s (no queue bound yet?)", key, r.ReplyText)
	default:
	}
	if !acked {
		return errors.New("events: broker nacked " + key)
	}
	return nil
}

func (p *Publisher) connect() error {
	if p.ch != nil && !p.ch.IsClosed() {
		return nil
	}
	p.reset()
	conn, err := amqp.Dial(p.URL)
	if err != nil {
		return fmt.Errorf("events: dial: %w", err)
	}
	ch, err := conn.Channel()
	if err == nil {
		err = ch.Confirm(false)
	}
	if err == nil {
		err = ch.ExchangeDeclare(Exchange, "topic", true, false, false, false, nil)
	}
	if err != nil {
		conn.Close()
		return fmt.Errorf("events: setup: %w", err)
	}
	p.conn, p.ch = conn, ch
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 1))
	return nil
}

func (p *Publisher) reset() {
	if p.conn != nil {
		p.conn.Close() // also closes the channel
	}
	p.conn, p.ch = nil, nil
}

func (p *Publisher) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reset()
}
