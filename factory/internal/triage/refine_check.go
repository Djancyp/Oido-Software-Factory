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

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Question ids (not sent to the model).
const (
	qSpecAddresses = "spec_addresses_ticket"
	qAcceptance    = "acceptance_observable"
	qNoScopeCreep  = "no_scope_creep"
)

// RefineInput is what a refiner handed back, next to the ticket it refined.
type RefineInput struct {
	Ticket     Ticket
	Spec       string
	Acceptance []string
}

// BuildRefineCheck: one request, three Noul questions over one shared state.
func BuildRefineCheck(in RefineInput) Request {
	t := in.Ticket
	t.Description = clip(t.Description, descRunes)
	acc := in.Acceptance
	if acc == nil {
		acc = []string{}
	}
	return Request{
		Model: Model,
		State: map[string]any{"ticket": t, "spec": clip(in.Spec, descRunes), "acceptance": acc},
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
func refineChecks(ans map[string]Answer) (spec, acceptance, scope float64, err error) {
	if spec, err = noul(ans, qSpecAddresses); err != nil {
		return
	}
	if acceptance, err = noul(ans, qAcceptance); err != nil {
		return
	}
	scope, err = noul(ans, qNoScopeCreep)
	return
}

// refineCheck runs one leased job. No key, or a task that is gone: the job is dropped.
func (s *Service) refineCheck(ctx context.Context, taskID pgtype.UUID, spec string, acceptance []string) error {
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
	})
	ctx, cancel := context.WithTimeout(ctx, triageTimeout)
	defer cancel()
	res, raw, err := s.TS.Ask(ctx, key, req)
	if err != nil {
		return err
	}
	a, b, c, err := refineChecks(res.Answers)
	if err != nil {
		return err
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return err
	}
	return s.inProject(ctx, t.ProjectID, func(q *store.Queries) error {
		if err := q.CreateRefineCheckRun(ctx, store.CreateRefineCheckRunParams{
			ProjectID: t.ProjectID, TaskID: taskID, Model: res.Model, Request: reqJSON, Response: raw,
			SpecAddressesTicket: a, AcceptanceObservable: b, NoScopeCreep: c,
		}); err != nil {
			return err
		}
		return q.DeleteRefineCheckJob(ctx, taskID)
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
	if err := s.refineCheck(ctx, lease.TaskID, lease.Spec, lease.Acceptance); err != nil {
		retry := backoff(lease.Attempts, err)
		if ferr := s.Q.RefineCheckFailed(ctx, store.RefineCheckFailedParams{TaskID: lease.TaskID, Error: friendly(err), RetrySecs: retry.Seconds()}); ferr != nil {
			err = errors.Join(err, ferr)
		}
		return true, fmt.Errorf("refine check %s: %w", lease.TaskID, err)
	}
	return true, nil
}
