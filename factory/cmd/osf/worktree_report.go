package main

// Worktree report (docs/architecture/agent-runner.md): the factory never
// reads repos, so osf run tells it the state of each ticket's worktree, with
// plain git: on every heartbeat for the claim it works, and at start for the
// worktrees it kept after a failure (orphans). Names and counts only, never
// file contents.

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// worktreeReport: the heartbeat's worktree field.
type worktreeReport struct {
	Path      string `json:"path"`
	Branch    string `json:"branch"`   // "" = detached HEAD
	HeadSHA   string `json:"head_sha"` // "" = no commit yet
	Ahead     int    `json:"ahead"`    // commits on HEAD not on the PR base
	Behind    int    `json:"behind"`   // commits on the PR base not on HEAD
	Dirty     bool   `json:"dirty"`    // uncommitted or untracked changes
	UpdatedAt string `json:"updated_at"`
}

// The factory's caps (it answers 400 beyond them).
const (
	maxReportPath   = 500
	maxReportBranch = 255
)

// clipPath keeps a path within maxReportPath runes, keeping its end (the
// ticket key) and marking the cut with "…".
func clipPath(p string) string {
	if r := []rune(p); len(r) > maxReportPath {
		return "…" + string(r[len(r)-maxReportPath+1:])
	}
	return p
}

// readWorktree reports wt's state; base is the ref ahead/behind count
// against (the PR base, "origin/main"), "" = ahead of every remote branch,
// behind 0. --no-optional-locks: the agent may be committing right now, and
// status must not take the index lock from under it.
func readWorktree(ctx context.Context, wt, base string) (*worktreeReport, error) {
	st, err := gitIn(ctx, wt, "--no-optional-locks", "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	r := &worktreeReport{Path: clipPath(wt), Dirty: st != "", UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	r.Branch, _ = gitIn(ctx, wt, "branch", "--show-current")
	r.Branch = clip(r.Branch, maxReportBranch)
	if r.HeadSHA, err = gitIn(ctx, wt, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return r, nil // no commit yet: nothing ahead or behind
	}
	if base != "" {
		out, err := gitIn(ctx, wt, "rev-list", "--left-right", "--count", base+"...HEAD")
		if err != nil {
			return nil, err
		}
		if _, err := fmt.Sscan(out, &r.Behind, &r.Ahead); err != nil {
			return nil, fmt.Errorf("rev-list --left-right: %q: %w", out, err)
		}
		return r, nil
	}
	out, err := gitIn(ctx, wt, "rev-list", "--count", "HEAD", "--not", "--remotes")
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Sscan(out, &r.Ahead); err != nil {
		return nil, fmt.Errorf("rev-list --count: %q: %w", out, err)
	}
	return r, nil
}

// orphanWorktree: POST /agent/worktrees, a worktree kept after a failure.
type orphanWorktree struct {
	Key    string `json:"key"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Ahead  int    `json:"ahead"`
	Dirty  bool   `json:"dirty"`
	Reason string `json:"reason"`
}

func (c *client) reportWorktree(ctx context.Context, o orphanWorktree) error {
	return c.do(ctx, "/agent/worktrees", o, nil)
}

func (c *client) dropWorktree(ctx context.Context, key string) error {
	return c.send(ctx, "DELETE", "/agent/worktrees/"+url.PathEscape(key), nil, nil)
}

// reportedWorktrees: what this token reported as orphaned, anywhere.
func (c *client) reportedWorktrees(ctx context.Context) ([]orphanWorktree, error) {
	var out struct {
		Worktrees []orphanWorktree `json:"worktrees"`
	}
	err := c.send(ctx, "GET", "/agent/worktrees", nil, &out)
	return out.Worktrees, err
}

// syncOrphans runs after cleanWorktrees' scan: kept are the worktrees it
// kept with unpushed work (reported), removed the keys it removed (dropped).
// An earlier report under one of roots that is neither (deleted by hand) is
// dropped too; another machine's (other roots) is left alone. Best effort:
// the factory's list is only a view.
func syncOrphans(ctx context.Context, c *client, roots []string, kept []orphanWorktree, removed []string) {
	for _, o := range kept {
		if err := c.reportWorktree(ctx, o); err != nil {
			log.Printf("%s: worktree report: %v", o.Key, err)
		}
	}
	reported, err := c.reportedWorktrees(ctx)
	if err != nil {
		reported = nil // the drops below are still sent
	}
	for _, o := range reported {
		under := slices.ContainsFunc(roots, func(r string) bool {
			rel, err := filepath.Rel(filepath.Join(r, ".osf/wt"), o.Path)
			return err == nil && filepath.IsLocal(rel)
		})
		if under && !slices.ContainsFunc(kept, func(k orphanWorktree) bool { return strings.EqualFold(k.Key, o.Key) }) &&
			!slices.ContainsFunc(removed, func(k string) bool { return strings.EqualFold(k, o.Key) }) {
			removed = append(removed, o.Key)
		}
	}
	for _, key := range removed {
		if err := c.dropWorktree(ctx, key); err != nil && !isStatus(err, 404) {
			log.Printf("%s: worktree report: %v", key, err)
		}
	}
}
