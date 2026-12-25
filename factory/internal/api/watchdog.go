package api

// Stuck-ticket watchdog (agent-queue.md ADR-Q10): on the reaper's ticker it
// flags tickets that sit still, and clears each flag once its condition ends.
// It only tells people: moving a ticket stays with them and the reaper.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/notify"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
)

// WatchdogInterval: how often the reaper's loop runs the watchdog.
const WatchdogInterval = 5 * time.Minute

const (
	flagLeaseStale    = "lease_stale"
	flagNoPR          = "no_pr"
	flagFeedbackLoop  = "feedback_loop"
	flagWaitingReview = "waiting_review"
	flagWaitingQA     = "waiting_qa"
)

var flagKinds = []string{flagLeaseStale, flagNoPR, flagFeedbackLoop, flagWaitingReview, flagWaitingQA}

// watchdogSettings is projects.watchdog; its defaults are the column's
// (migration 000050).
type watchdogSettings struct {
	NoPRHours      int      `json:"no_pr_hours"`
	FeedbackRounds int      `json:"feedback_rounds"`
	ReviewDays     int      `json:"waiting_review_days"`
	QADays         int      `json:"waiting_qa_days"`
	Disabled       []string `json:"disabled"` // flag kinds turned off
}

// validate: "" or why c is rejected.
func (c watchdogSettings) validate() string {
	switch {
	case c.NoPRHours < 1 || c.NoPRHours > 720:
		return "no_pr_hours must be 1-720"
	case c.FeedbackRounds < 1 || c.FeedbackRounds > syncer.MaxFeedbackRounds:
		return fmt.Sprintf("feedback_rounds must be 1-%d: the next round parks the ticket", syncer.MaxFeedbackRounds)
	case c.ReviewDays < 1 || c.ReviewDays > 90 || c.QADays < 1 || c.QADays > 90:
		return "waiting_review_days and waiting_qa_days must be 1-90"
	}
	for _, k := range c.Disabled {
		if !slices.Contains(flagKinds, k) {
			return fmt.Sprintf("disabled: unknown flag %q", k)
		}
	}
	return ""
}

// flagsOf: the flags a ticket should have at now, kind → stuck since.
func flagsOf(f store.WatchFactsRow, c watchdogSettings, now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	set := func(kind string, on bool, since time.Time) {
		if on && !slices.Contains(c.Disabled, kind) {
			out[kind] = since
		}
	}
	longer := func(since time.Time, d time.Duration) bool { return now.Sub(since) > d }
	const day = 24 * time.Hour
	claimed := f.ClaimRole != ""
	entered := f.ColumnSince.Time

	set(flagLeaseStale, claimed && f.LeaseUntil.Time.Before(now), f.LeaseUntil.Time)
	set(flagNoPR, f.ClaimRole == string(store.AgentRoleCode) && !f.HasPr &&
		longer(f.ClaimedAt.Time, time.Duration(c.NoPRHours)*time.Hour), f.ClaimedAt.Time)
	set(flagFeedbackLoop, int(f.FeedbackRounds) >= c.FeedbackRounds && !f.PrHealthy, now)
	// Review: past the column claims work in, or still in it with a PR up.
	set(flagWaitingReview, f.Active && !f.PostMerge && !claimed && (!f.FirstActive || f.OpenPr) &&
		longer(entered, time.Duration(c.ReviewDays)*day), entered)
	set(flagWaitingQA, f.Active && f.PostMerge && !claimed &&
		longer(entered, time.Duration(c.QADays)*day), entered)
	return out
}

type taskFlag struct {
	task  pgtype.UUID
	kind  string
	since time.Time
}

// flagChanges compares the stored flags with what the facts say now. A flag
// that still holds is in neither list, so it is announced only once.
func flagChanges(facts []store.WatchFactsRow, have []store.ListTaskFlagsRow, c watchdogSettings, now time.Time) (set, clear []taskFlag) {
	type key struct {
		task pgtype.UUID
		kind string
	}
	stored := map[key]bool{}
	for _, f := range have {
		stored[key{f.TaskID, f.Kind}] = true
	}
	holds := map[key]bool{}
	for _, f := range facts {
		want := flagsOf(f, c, now)
		for _, kind := range flagKinds {
			since, ok := want[kind]
			if !ok {
				continue
			}
			k := key{f.ID, kind}
			holds[k] = true
			if !stored[k] {
				set = append(set, taskFlag{f.ID, kind, since})
			}
		}
	}
	for _, f := range have { // also of tickets since closed or archived
		if !holds[key{f.TaskID, f.Kind}] {
			clear = append(clear, taskFlag{f.TaskID, f.Kind, f.Since.Time})
		}
	}
	return set, clear
}

// flagSummary: the notification's text.
func flagSummary(kind string, c watchdogSettings) string {
	switch kind {
	case flagLeaseStale:
		return "The agent's lease ran out and the ticket was not handed back"
	case flagNoPR:
		return fmt.Sprintf("Claimed for over %d h with no pull request", c.NoPRHours)
	case flagFeedbackLoop:
		return fmt.Sprintf("Sent back by checks or review %d times or more", c.FeedbackRounds)
	case flagWaitingReview:
		return fmt.Sprintf("Waiting for review for over %d d", c.ReviewDays)
	default:
		return fmt.Sprintf("Merged, waiting to be released for over %d d", c.QADays)
	}
}

// WatchOnce checks every project. One that fails doesn't hold up the others.
func (s *Server) WatchOnce(ctx context.Context, now time.Time) error {
	projects, err := s.Q.ListWatchdogs(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range projects {
		if err := s.watchProject(ctx, p.ID, p.Watchdog, now); err != nil {
			errs = append(errs, fmt.Errorf("project %s: %w", p.ID, err))
		}
	}
	return errors.Join(errs...)
}

// watchProject runs under the project lock, so facts can't change between the
// check and the flag. A flag commits together with its one notification.
func (s *Server) watchProject(ctx context.Context, pid pgtype.UUID, settings json.RawMessage, now time.Time) error {
	var c watchdogSettings
	if err := json.Unmarshal(settings, &c); err != nil {
		return err
	}
	return s.tx(ctx, func(q *store.Queries) error {
		if _, err := q.LockProjectByID(ctx, pid); errors.Is(err, pgx.ErrNoRows) {
			return nil // deleted meanwhile
		} else if err != nil {
			return err
		}
		facts, err := q.WatchFacts(ctx, pid)
		if err != nil {
			return err
		}
		have, err := q.ListTaskFlags(ctx, pid)
		if err != nil {
			return err
		}
		set, clear := flagChanges(facts, have, c, now)
		for _, f := range clear {
			if _, err := q.ClearTaskFlag(ctx, store.ClearTaskFlagParams{TaskID: f.task, Kind: f.kind}); err != nil {
				return err
			}
			if err := audit.Record(ctx, q, pid, f.task, audit.System, "task.unflag", map[string]any{"flag": f.kind}); err != nil {
				return err
			}
		}
		for _, f := range set {
			n, err := q.SetTaskFlag(ctx, store.SetTaskFlagParams{TaskID: f.task, ProjectID: pid, Kind: f.kind,
				Since: pgtype.Timestamptz{Time: f.since, Valid: true}})
			if err != nil {
				return err
			} else if n == 0 {
				continue
			}
			detail := map[string]any{"flag": f.kind, "since": f.since, "summary": flagSummary(f.kind, c)}
			if err := audit.Record(ctx, q, pid, f.task, audit.System, "task.flag", detail); err != nil {
				return err
			}
			if err := notify.Fanout(ctx, q, pid, f.task, "task.flag", detail, audit.System); err != nil {
				return err
			}
		}
		return nil
	})
}

// setWatchdog: {"no_pr_hours", "feedback_rounds", "waiting_review_days",
// "waiting_qa_days", "disabled": [kind]} (owner). Replaces the settings; flags
// follow at the watchdog's next run.
func (s *Server) setWatchdog(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var c watchdogSettings
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil {
		http.Error(w, "need no_pr_hours, feedback_rounds, waiting_review_days, waiting_qa_days and disabled", http.StatusBadRequest)
		return
	}
	if badRequest(w, c.validate()) {
		return
	}
	c.Disabled = orEmpty(c.Disabled)
	slices.Sort(c.Disabled)
	c.Disabled = slices.Compact(c.Disabled)
	raw, err := json.Marshal(c)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	uid := userID(r.Context())
	var p store.Project
	err = s.tx(r.Context(), func(q *store.Queries) error {
		old, err := q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: uid})
		if err != nil {
			return err
		}
		if p, err = q.SetWatchdog(r.Context(), store.SetWatchdogParams{ID: id, OwnerID: uid, Watchdog: raw}); err != nil {
			return err
		}
		return record(r, q, id, noTask, "project.watchdog", map[string]any{"old": old.Watchdog, "new": p.Watchdog})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}
