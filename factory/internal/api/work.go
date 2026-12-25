package api

// Work view (board.md, Work view): the tickets in flight, grouped by repo
// and developer, with the leftovers (orphans) and collisions (overlaps).
// A fixed number of queries whatever the board's size; the rest is Go.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/queue"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

type workJSON struct {
	Repos    []workRepo    `json:"repos"`
	Orphans  []workOrphan  `json:"orphans"`
	Overlaps []workOverlap `json:"overlaps"`
}

type workRepo struct {
	Repo       *string         `json:"repo"` // owner/name; null = not known yet
	Developers []workDeveloper `json:"developers"`
}

type workDeveloper struct {
	User  *workUser  `json:"user"` // null = nobody claimed it or is assigned
	Items []workItem `json:"items"`
}

type workUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type workItem struct {
	TaskID         pgtype.UUID               `json:"task_id"`
	Key            string                    `json:"key"`
	Title          string                    `json:"title"`
	StatusID       pgtype.UUID               `json:"status_id"`
	Status         string                    `json:"status"`
	Claim          *workClaim                `json:"claim"`  // null = handed back, or worked on without an agent
	Branch         *string                   `json:"branch"` // null = not known
	PRs            []store.ListProjectPRsRow `json:"prs"`
	Checks         workChecks                `json:"checks"`
	FeedbackRounds int32                     `json:"feedback_rounds"`
	Touches        []string                  `json:"touches"`
	BlastRadius    store.NullBlastRadius     `json:"blast_radius"`
	Worktree       json.RawMessage           `json:"worktree"` // osf run's last report; null = none
	Flags          []workFlag                `json:"flags"`    // the watchdog's (watchdog.go)
}

type workFlag struct {
	Kind  string             `json:"kind"`
	Since pgtype.Timestamptz `json:"since"`
}

type workClaim struct {
	Agent          string             `json:"agent"`
	User           string             `json:"user"`
	Role           store.AgentRole    `json:"role"`
	ClaimedAt      pgtype.Timestamptz `json:"claimed_at"`
	LeaseExpiresAt pgtype.Timestamptz `json:"lease_expires_at"`
	LastHeartbeat  time.Time          `json:"last_heartbeat"`
	Stale          bool               `json:"stale"` // past its lease, not reaped yet
}

// workChecks: the worst result over the ticket's open PRs, newest push of
// each (failure > pending > success); "" = no runs.
type workChecks struct {
	Static  string `json:"static"`
	Dynamic string `json:"dynamic"`
}

// workOrphan: a worktree osf run kept, or a handed-back branch without an
// open PR. Path, ahead, dirty and reason are null for a branch.
type workOrphan struct {
	Kind       string             `json:"kind"` // worktree | branch
	TaskID     pgtype.UUID        `json:"task_id"`
	Key        string             `json:"key"`
	Branch     string             `json:"branch"`
	Path       *string            `json:"path"`
	Ahead      *int32             `json:"ahead"`
	Dirty      *bool              `json:"dirty"`
	Reason     *string            `json:"reason"`
	Agent      string             `json:"agent"`
	User       string             `json:"user"`
	ReportedAt pgtype.Timestamptz `json:"reported_at"`
}

type workOverlap struct {
	Tasks [2]string `json:"tasks"` // keys, lower number first
	Paths []string  `json:"paths"` // the touches of either that collide
}

// workFacts: what the queries return.
type workFacts struct {
	key       string // project key
	tasks     []store.ListWorkRow
	claims    []store.ListClaimsRow
	prs       []store.ListProjectPRsRow
	worktrees []store.ListProjectWorktreesRow
	branches  []store.ListOrphanBranchesRow
	repos     []string // the project's
	flags     []store.ListTaskFlagsRow
}

// getWork: GET /projects/{id}/work, members only (else 404).
func (s *Server) getWork(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	p, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)})
	if s.boardErr(w, r, err, "") {
		return
	}
	f := workFacts{key: p.Key}
	if f.tasks, err = s.Q.ListWork(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.claims, err = s.Q.ListClaims(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.prs, err = s.Q.ListProjectPRs(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.worktrees, err = s.Q.ListProjectWorktrees(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.branches, err = s.Q.ListOrphanBranches(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.repos, err = s.Q.ProjectRepoNames(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	if f.flags, err = s.Q.ListTaskFlags(ctx, pid); s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, f.build(time.Now()))
}

func (f workFacts) build(now time.Time) workJSON {
	claims := map[pgtype.UUID]store.ListClaimsRow{}
	for _, c := range f.claims {
		claims[c.TaskID] = c
	}
	prs := map[pgtype.UUID][]store.ListProjectPRsRow{}
	for _, p := range f.prs {
		prs[p.TaskID] = append(prs[p.TaskID], p)
	}
	flags := map[pgtype.UUID][]workFlag{}
	for _, fl := range f.flags {
		flags[fl.TaskID] = append(flags[fl.TaskID], workFlag{fl.Kind, fl.Since})
	}

	type group struct{ repo, user string } // "" = unknown
	items := map[group][]workItem{}
	names := map[string]string{} // user id → name
	coding := []workItem{}       // what can collide: a refining claim changes no files
	for _, t := range f.tasks {
		it := workItem{
			TaskID: t.ID, Key: fmt.Sprintf("%s-%d", f.key, t.Number), Title: t.Title, StatusID: t.StatusID, Status: t.Status,
			PRs: orEmpty(prs[t.ID]), Checks: worstChecks(prs[t.ID]), FeedbackRounds: t.FeedbackRounds,
			Touches: orEmpty(t.Touches), BlastRadius: t.BlastRadius, Flags: orEmpty(flags[t.ID]),
		}
		branch := t.Branch
		c, claimed := claims[t.ID]
		if claimed {
			it.Claim, it.Worktree = claimOf(c, now), c.Worktree
			var wt worktreeReport
			if len(c.Worktree) > 0 && json.Unmarshal(c.Worktree, &wt) == nil && wt.Branch != "" {
				branch = wt.Branch
			} else if branch == "" && c.Role == store.AgentRoleCode {
				branch = strings.ToLower(it.Key) + "-" + slug(t.Title) // the one the claim suggested
			}
		}
		if branch != "" {
			it.Branch = &branch
		}
		repo := t.Repo
		if repo == "" && len(f.repos) == 1 {
			repo = f.repos[0] // no PR or issue yet, but only one place it can go
		}
		g := group{repo, t.UserID}
		items[g] = append(items[g], it)
		names[t.UserID] = t.UserName
		if !claimed || c.Role == store.AgentRoleCode {
			coding = append(coding, it)
		}
	}

	groups := make([]group, 0, len(items))
	for g := range items {
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b group) int {
		return cmp.Or(unknownLast(a.repo, b.repo), cmp.Compare(a.repo, b.repo),
			unknownLast(a.user, b.user), cmp.Compare(names[a.user], names[b.user]), cmp.Compare(a.user, b.user))
	})
	out := workJSON{Repos: []workRepo{}, Orphans: f.orphans(claims, now), Overlaps: overlapsOf(coding)}
	for i, g := range groups {
		if i == 0 || groups[i-1].repo != g.repo {
			wr := workRepo{}
			if g.repo != "" {
				wr.Repo = ptr(g.repo)
			}
			out.Repos = append(out.Repos, wr)
		}
		d := workDeveloper{Items: items[g]}
		if g.user != "" {
			d.User = &workUser{ID: g.user, Name: names[g.user]}
		}
		last := &out.Repos[len(out.Repos)-1]
		last.Developers = append(last.Developers, d)
	}
	return out
}

func unknownLast(a, b string) int {
	switch {
	case a == "" && b != "":
		return 1
	case a != "" && b == "":
		return -1
	}
	return 0
}

// claimOf: a claim and each heartbeat set the lease to LeaseDuration from
// then, so the lease tells when the last one was. A revoked token's lease is
// cut short; the heartbeat then reads early, but never before the claim.
func claimOf(c store.ListClaimsRow, now time.Time) *workClaim {
	beat := c.LeaseUntil.Time.Add(-LeaseDuration)
	if beat.Before(c.ClaimedAt.Time) {
		beat = c.ClaimedAt.Time
	}
	return &workClaim{Agent: c.Agent, User: c.UserName, Role: c.Role, ClaimedAt: c.ClaimedAt,
		LeaseExpiresAt: c.LeaseUntil, LastHeartbeat: beat, Stale: !c.LeaseUntil.Time.After(now)}
}

func worstChecks(prs []store.ListProjectPRsRow) (out workChecks) {
	rank := []string{"", "success", "pending", "failure"}
	worse := func(a, b string) string {
		if slices.Index(rank, b) > slices.Index(rank, a) {
			return b
		}
		return a
	}
	for _, p := range prs {
		if p.State == "open" {
			out.Static, out.Dynamic = worse(out.Static, p.StaticChecks), worse(out.Dynamic, p.DynamicChecks)
		}
	}
	return out
}

// orphans: kept worktrees, then branches, of tickets nobody holds. A branch
// whose worktree is listed is not repeated.
func (f workFacts) orphans(claims map[pgtype.UUID]store.ListClaimsRow, now time.Time) []workOrphan {
	live := func(task pgtype.UUID) bool {
		c, ok := claims[task]
		return ok && c.LeaseUntil.Time.After(now)
	}
	type ref struct {
		task   pgtype.UUID
		branch string
	}
	listed := map[ref]bool{}
	out := []workOrphan{}
	for _, wt := range f.worktrees {
		if live(wt.TaskID) {
			continue
		}
		listed[ref{wt.TaskID, wt.Branch}] = true
		out = append(out, workOrphan{Kind: "worktree", TaskID: wt.TaskID, Key: wt.Key, Branch: wt.Branch,
			Path: ptr(wt.Path), Ahead: ptr(wt.Ahead), Dirty: ptr(wt.Dirty), Reason: ptr(wt.Reason),
			Agent: wt.Agent, User: wt.UserName, ReportedAt: wt.ReportedAt})
	}
	for _, b := range f.branches {
		if live(b.TaskID) || listed[ref{b.TaskID, b.Branch}] {
			continue
		}
		out = append(out, workOrphan{Kind: "branch", TaskID: b.TaskID, Key: b.Key, Branch: b.Branch,
			Agent: b.Agent, User: b.UserName, ReportedAt: b.ReportedAt})
	}
	return out
}

// overlapsOf: pairs whose touches collide by the claim gate's own rule
// (queue.Overlaps).
func overlapsOf(items []workItem) []workOverlap {
	out := []workOverlap{}
	for i, a := range items {
		for _, b := range items[i+1:] {
			if !queue.Overlaps(a.Touches, b.Touches) {
				continue
			}
			paths := []string{}
			for _, p := range a.Touches {
				if queue.Overlaps([]string{p}, b.Touches) {
					paths = append(paths, p)
				}
			}
			for _, p := range b.Touches {
				if queue.Overlaps([]string{p}, a.Touches) {
					paths = append(paths, p)
				}
			}
			slices.Sort(paths)
			out = append(out, workOverlap{Tasks: [2]string{a.Key, b.Key}, Paths: slices.Compact(paths)})
		}
	}
	return out
}
