package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
)

// RabbitMQ topology owned by factory (ADR-I01). The gateway publishes to
// exchange "github" with routing key "<event>.<action>".
const (
	Exchange    = "github"
	Queue       = "factory.github"
	RetryQueue  = "factory.github.retry"  // TTL, then dead-letters back to Queue
	ParkedQueue = "factory.github.parked" // gave up; inspect in the management UI
	MaxAttempts = 10
)

// RetryDelay is how long a failed event waits before the next attempt.
var RetryDelay = 30 * time.Second

// Consume processes issue/label events until ctx ends, redialling on any
// connection loss.
func (s *Syncer) Consume(ctx context.Context, url string) {
	for ctx.Err() == nil {
		if err := s.consume(ctx, url); err != nil && ctx.Err() == nil {
			slog.Warn("github events consumer stopped; reconnecting", "err", err)
			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
			}
		}
	}
}

// Declare sets up exchange, queues and bindings (idempotent).
func Declare(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(Exchange, "topic", true, false, false, false, nil); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(Queue, true, false, false, false, amqp.Table{
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": RetryQueue,
	}); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(RetryQueue, true, false, false, false, amqp.Table{
		"x-message-ttl":             RetryDelay.Milliseconds(),
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": Queue,
	}); err != nil {
		return err
	}
	if _, err := ch.QueueDeclare(ParkedQueue, true, false, false, false, nil); err != nil {
		return err
	}
	for _, key := range []string{"issues.*", "label.*", "pull_request.*", "check_suite.*", "check_run.*", "pull_request_review.*", "deployment.*", "deployment_status.*"} {
		if err := ch.QueueBind(Queue, key, Exchange, false, nil); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) consume(ctx context.Context, url string) error {
	conn, err := amqp.Dial(url)
	if err != nil {
		return err
	}
	defer conn.Close()
	ch, err := conn.Channel()
	if err != nil {
		return err
	}
	if err := Declare(ch); err != nil {
		return err
	}
	if err := ch.Qos(10, 0, false); err != nil {
		return err
	}
	msgs, err := ch.ConsumeWithContext(ctx, Queue, "factory-sync", false, false, false, false, nil)
	if err != nil {
		return err
	}
	slog.Info("github events consumer started", "queue", Queue)
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-msgs:
			if !ok {
				return fmt.Errorf("delivery channel closed")
			}
			if err := s.settle(ch, d, s.HandleEvent(ctx, d.RoutingKey, d.Body, d.MessageId)); err != nil {
				return err
			}
		}
	}
}

// settle acks, retries (nack → retry queue) or parks a delivery.
func (s *Syncer) settle(ch *amqp.Channel, d amqp.Delivery, err error) error {
	if err == nil {
		return d.Ack(false)
	}
	attempts := deaths(d) + 1
	slog.Warn("github event failed", "key", d.RoutingKey, "delivery", d.MessageId, "attempt", attempts, "err", err)
	if attempts < MaxAttempts {
		return d.Nack(false, false)
	}
	h := amqp.Table{}
	for k, v := range d.Headers {
		h[k] = v
	}
	h["x-last-error"] = err.Error()
	h["x-routing-key"] = d.RoutingKey
	if perr := ch.PublishWithContext(context.Background(), "", ParkedQueue, false, false, amqp.Publishing{
		ContentType: d.ContentType, MessageId: d.MessageId, Type: d.Type, Headers: h, Body: d.Body,
		DeliveryMode: amqp.Persistent,
	}); perr != nil {
		return d.Nack(false, false) // keep retrying rather than lose it
	}
	return d.Ack(false)
}

// deaths counts how often this message was dead-lettered out of Queue.
func deaths(d amqp.Delivery) int {
	xs, _ := d.Headers["x-death"].([]any)
	for _, x := range xs {
		if t, ok := x.(amqp.Table); ok && t["queue"] == Queue {
			if n, ok := t["count"].(int64); ok {
				return int(n)
			}
		}
	}
	return 0
}

// HandleEvent applies one webhook payload; delivery is its X-GitHub-Delivery
// (the AMQP MessageId, "" in tests). Exported for tests.
//
// Replay audit (GitHub redeliveries, the retry queue): issues, pull_request
// and label re-read or merge state, so a replay changes nothing. The one
// non-idempotent effect is feedback() (check failures and change requests:
// an audit row, notifications, a round counted); it dedupes by delivery
// through MarkDelivery. A handler that adds audits or notifications must too.
// deployment / deployment_status dedupe through the deployments table
// (unique per project, deployment and state; deploy.go).
func (s *Syncer) HandleEvent(ctx context.Context, routingKey string, body []byte, delivery string) error {
	event, action, _ := strings.Cut(routingKey, ".")
	var p struct {
		Issue       *github.Issue            `json:"issue"`
		PullRequest *github.PullRequest      `json:"pull_request"`
		CheckSuite  *github.CheckSuite       `json:"check_suite"`
		CheckRun    *github.CheckRun         `json:"check_run"`
		Review      *github.Review           `json:"review"`
		Deployment  *github.Deployment       `json:"deployment"`
		DeployState *github.DeploymentStatus `json:"deployment_status"`
		Repository  struct {
			ID            int64  `json:"id"`
			FullName      string `json:"full_name"`
			DefaultBranch string `json:"default_branch"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		slog.Warn("github event: bad JSON, dropped", "key", routingKey, "err", err)
		return nil // retrying won't fix it
	}
	switch event {
	case "issues":
		if p.Issue == nil {
			return nil
		}
		return s.ApplyIssue(ctx, p.Repository.ID, *p.Issue, action)
	case "pull_request":
		if p.PullRequest == nil {
			return nil
		}
		if err := s.ApplyPullRequest(ctx, p.Repository.ID, *p.PullRequest); err != nil {
			return err
		}
		if action == "opened" || action == "reopened" || action == "synchronize" || action == "ready_for_review" || action == "edited" {
			s.tryMerge(ctx, p.Repository.ID, p.PullRequest.Number)
		}
	case "check_suite":
		if p.CheckSuite == nil || action != "completed" && action != "requested" && action != "rerequested" {
			return nil
		}
		if err := s.ApplyCheckSuite(ctx, p.Repository.ID, *p.CheckSuite, delivery); err != nil {
			return err
		}
		if action == "completed" {
			for _, pr := range p.CheckSuite.PullRequests {
				s.tryMerge(ctx, p.Repository.ID, pr.Number)
			}
			s.mainChecked(ctx, p.Repository.ID, p.CheckSuite.HeadBranch, p.Repository.DefaultBranch)
		}
	case "check_run":
		if p.CheckRun == nil || action != "created" && action != "completed" && action != "rerequested" {
			return nil
		}
		if err := s.ApplyCheckRun(ctx, p.Repository.ID, *p.CheckRun, delivery); err != nil {
			return err
		}
		if action == "completed" {
			for _, pr := range p.CheckRun.PullRequests {
				s.tryMerge(ctx, p.Repository.ID, pr.Number)
			}
			s.mainChecked(ctx, p.Repository.ID, p.CheckRun.CheckSuite.HeadBranch, p.Repository.DefaultBranch)
		}
	case "pull_request_review":
		if p.Review == nil || p.PullRequest == nil {
			return nil
		}
		if action == "submitted" {
			if err := s.ApplyReview(ctx, p.Repository.ID, p.PullRequest.Number, *p.Review, delivery); err != nil {
				return err
			}
		}
		if action == "submitted" || action == "dismissed" {
			s.tryMerge(ctx, p.Repository.ID, p.PullRequest.Number)
		}
	case "deployment":
		// recorded only: a new deployment ships nothing until a status says so
		if p.Deployment == nil || action != "created" {
			return nil
		}
		return s.ApplyDeployment(ctx, p.Repository.ID, p.Repository.FullName, *p.Deployment, "created", "", delivery)
	case "deployment_status":
		if p.Deployment == nil || p.DeployState == nil || action != "created" {
			return nil
		}
		d, st := *p.Deployment, *p.DeployState
		if st.Environment != "" { // the status may name the environment it reached
			d.Environment = st.Environment
		}
		url := st.EnvironmentURL
		if url == "" {
			url = st.TargetURL
		}
		if url == "" {
			url = st.LogURL
		}
		return s.ApplyDeployment(ctx, p.Repository.ID, p.Repository.FullName, d, st.State, url, delivery)
	case "label":
		// renamed/recoloured/deleted label: issues aren't re-sent, so
		// reconcile the repo (cheap; merge handles the rename as remove+add)
		if action == "edited" || action == "deleted" {
			if err := s.Q.RequestReconcile(ctx, p.Repository.ID); err != nil {
				return err
			}
			s.Kick()
		}
	}
	return nil
}
