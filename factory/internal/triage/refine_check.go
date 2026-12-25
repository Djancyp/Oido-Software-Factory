package triage

// Shadow check of a refine hand-back (OSF-119): three atomic questions about
// the spec, stored and shown, never acted on. Enforcement waits for ~30 runs
// to compare against what happened to those tickets (triage.md).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/queue"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Question ids (not sent to the model).
const (
	qSpecAddresses = "spec_addresses_ticket"
	qAcceptance    = "acceptance_observable"
	qNoScopeCreep  = "no_scope_creep"
	qSensitive     = "touches_sensitive"
)

// Auto-approve (OSF-120): a high-blast refinement is approved without a click
// only when the check is sure it is harmless. Anything between stays held.
const (
	ApproveSensitiveMax = 0.2 // P(touches auth, secrets, billing, migrations, CI/deploy) at or below
	ApproveSpecMin      = 0.8 // P(spec addresses the ticket) at or above
)

// ApproveFacts is the project and task state the decision reads.
type ApproveFacts struct {
	Enabled          bool // projects.auto_approve
	Awaiting         bool // the policy held the task and nobody approved yet
	BlastHigh        bool // held for blast radius, not for a protected path
	ProtectedOverlap bool // touches hit projects.protected_paths: a person, always
}

// AutoApprove: only when the owner opted in, the hold is the blast radius
// alone, and the independent check is clearly sure on both questions.
func AutoApprove(f ApproveFacts, sensitive, spec float64) bool {
	return f.Enabled && f.Awaiting && f.BlastHigh && !f.ProtectedOverlap &&
		sensitive <= ApproveSensitiveMax && spec >= ApproveSpecMin
}

// RefineInput is what a refiner handed back, next to the ticket it refined.
type RefineInput struct {
	Ticket     Ticket
	Spec       string
	Acceptance []string
	Touches    []string
}

// BuildRefineCheck: one request, three Noul questions over one shared state.
func BuildRefineCheck(in RefineInput) Request {
	t := in.Ticket
	t.Description = clip(t.Description, descRunes)
	acc, touches := in.Acceptance, in.Touches
	if acc == nil {
		acc = []string{}
	}
	if touches == nil {
		touches = []string{}
	}
	return Request{
		Model: Model,
		State: map[string]any{"ticket": t, "spec": clip(in.Spec, descRunes), "acceptance": acc, "touches": touches},
		Questions: map[string]Question{
			qSpecAddresses: {
				Type:         "noul",
				Instructions: "Does `spec` describe the work that `ticket` asks for?",
				Criteria: map[string]string{
					"true":  "Doing what `spec` says would resolve `ticket`",
					"false": "`spec` is about something else, or leaves out the main thing `ticket` asks for",
				},
			},
			qAcceptance: {
				Type:         "noul",
				Instructions: "Can each item in `acceptance` be checked as done or not done by looking at the result?",
				Criteria: map[string]string{
					"true":  "Every item names an observable result, a behavior or a test that passes or fails",
					"false": "Some item is a wish or a vague quality (\"works well\", \"clean code\"), or the list is empty",
				},
			},
			qSensitive: {
				Type:         "noul",
				Instructions: "Does the work in `spec` change authentication, authorization, secrets, billing, data migrations, or CI and deploy configuration, or change any path in `touches` that holds such code?",
				Criteria: map[string]string{
					"true":  "It changes how users or machines are identified or allowed, handles credentials or keys, charges money, alters or deletes stored data, or changes build, release or deploy pipelines",
					"false": "It changes ordinary features, UI, tests or documentation only",
				},
			},
			qNoScopeCreep: {
				Type:         "noul",
				Instructions: "Does `spec` stay within what `ticket` asks for?",
				Criteria: map[string]string{
					"true":  "Everything in `spec` is needed for `ticket`",
					"false": "`spec` adds features, refactors or changes that `ticket` does not ask for",
				},
			},
		},
	}
}

// refineChecks reads the three answers; a missing one is an error, never a "no".
func refineChecks(ans map[string]Answer) (spec, acceptance, scope, sensitive float64, err error) {
	if spec, err = noul(ans, qSpecAddresses); err != nil {
		return
	}
	if acceptance, err = noul(ans, qAcceptance); err != nil {
		return
	}
	if scope, err = noul(ans, qNoScopeCreep); err != nil {
		return
	}
	sensitive, err = noul(ans, qSensitive)
	return
}

// refineCheck runs one leased job. No key, or a task that is gone: the job is dropped.
func (s *Service) refineCheck(ctx context.Context, taskID pgtype.UUID, spec string, acceptance, touches []string) error {
	t, err := s.Q.TriageTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Q.DeleteRefineCheckJob(ctx, taskID)
	} else if err != nil {
		return err
	}
	cfg, err := s.Q.TriageKey(ctx, t.ProjectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Q.DeleteRefineCheckJob(ctx, taskID) // key removed: checks off
	} else if err != nil {
		return err
	}
	key, err := s.Keys.Open(cfg.KeyEnc, t.ProjectID.Bytes[:])
	if err != nil {
		return err
	}
	req := BuildRefineCheck(RefineInput{
		Ticket:     Ticket{Key: fmt.Sprintf("%s-%d", t.ProjectKey, t.Number), Title: t.Title, Description: t.Description, Source: Source(t.Repo)},
		Spec:       spec,
		Acceptance: acceptance,
		Touches:    touches,
	})
	ctx, cancel := context.WithTimeout(ctx, triageTimeout)
	defer cancel()
	res, raw, err := s.TS.Ask(ctx, key, req)
	if err != nil {
		return err
	}
	a, b, c, d, err := refineChecks(res.Answers)
	if err != nil {
		return err
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return s.inProject(ctx, t.ProjectID, func(q *store.Queries) error {
		runID, err := q.CreateRefineCheckRun(ctx, store.CreateRefineCheckRunParams{
			ProjectID: t.ProjectID, TaskID: taskID, Model: res.Model, Request: reqJSON, Response: raw,
			SpecAddressesTicket: a, AcceptanceObservable: b, NoScopeCreep: c, TouchesSensitive: pgtype.Float8{Float64: d, Valid: true},
		})
		if err != nil {
			return err
		}
		// A re-refine meanwhile replaced the job: this verdict is about an old spec.
		if n, err := q.FinishRefineCheckJob(ctx, store.FinishRefineCheckJobParams{TaskID: taskID, Spec: spec, Column3: touches}); err != nil || n == 0 {
			return err
		}
		f, err := q.AutoApproveFacts(ctx, taskID)
		if err != nil {
			return err
		}
		if !AutoApprove(ApproveFacts{
			Enabled: f.AutoApprove, Awaiting: f.Awaiting,
			BlastHigh:        f.BlastRadius.Valid && f.BlastRadius.BlastRadius == store.BlastRadiusHigh,
			ProtectedOverlap: queue.Overlaps(touches, f.ProtectedPaths),
		}, d, a) {
			return nil
		}
		if n, err := q.AutoApproveTask(ctx, taskID); err != nil || n == 0 {
			return err
		}
		return audit.Record(ctx, q, t.ProjectID, taskID, audit.Triage, "task.approve", map[string]any{
			"via": "auto_approve", "check_run_id": runID, "touches_sensitive": d, "spec_addresses_ticket": a,
		})
	})
}

// runRefineCheck leases and runs one shadow check; failures back off like triage's.
func (s *Service) runRefineCheck(ctx context.Context) (ok bool, err error) {
	lease, err := s.Q.LeaseRefineCheck(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := s.refineCheck(ctx, lease.TaskID, lease.Spec, lease.Acceptance, lease.Touches); err != nil {
		retry := backoff(lease.Attempts, err)
		if ferr := s.Q.RefineCheckFailed(ctx, store.RefineCheckFailedParams{TaskID: lease.TaskID, Error: friendly(err), RetrySecs: retry.Seconds()}); ferr != nil {
			err = errors.Join(err, ferr)
		}
		return true, fmt.Errorf("refine check %s: %w", lease.TaskID, err)
	}
	return true, nil
}
