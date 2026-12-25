// Package github is factory's GitHub REST client for issue sync
// (docs/architecture/github-issues.md). Tokens come from auth-gateway's
// internal API (ADR-I02), scoped to one repo; repos are addressed by numeric
// id (/repositories/{id}), so renames and transfers don't break links.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"sync"
	"time"
)

// Repo identifies a repo and the installation that grants it.
// Merge set: the token gets the auto-merge permissions instead of the issue
// sync ones, so an installation that hasn't accepted them only loses
// auto-merge. Part of the token cache key.
// Deploy set: read-only contents, for the compare API (deploy signals,
// OSF-128).
// Checks set: read-only contents and checks, for the base branch's CI state
// (main-green gate, OSF-134).
type Repo struct {
	InstallationID int64
	ID             int64
	Merge          bool
	Deploy         bool
	Checks         bool
}

var (
	issuePerms  = map[string]string{"issues": "write", "metadata": "read"}
	mergePerms  = map[string]string{"contents": "write", "pull_requests": "write", "checks": "read", "metadata": "read"}
	deployPerms = map[string]string{"contents": "read", "pull_requests": "read", "metadata": "read"}
	checksPerms = map[string]string{"contents": "read", "checks": "read", "metadata": "read"}
)

// ---- tokens

// Tokens mints repo-scoped installation tokens at the gateway and caches
// them until 5 min before expiry.
type Tokens struct {
	GatewayURL string // http://auth-gateway:8081
	Secret     string
	HTTP       *http.Client
	Now        func() time.Time // tests

	mu    sync.Mutex
	cache map[Repo]token
}

type token struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ErrNoInstallation: the installation is suspended or gone (gateway 404).
var ErrNoInstallation = errors.New("github: installation suspended or removed")

func (t *Tokens) Token(ctx context.Context, r Repo) (string, error) {
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	t.mu.Lock()
	defer t.mu.Unlock() // ponytail: one lock for all repos; per-key locks if minting gets slow
	if c, ok := t.cache[r]; ok && now().Before(c.ExpiresAt.Add(-5*time.Minute)) {
		return c.Token, nil
	}
	perms := issuePerms
	switch {
	case r.Merge:
		perms = mergePerms
	case r.Deploy:
		perms = deployPerms
	case r.Checks:
		perms = checksPerms
	}
	body, _ := json.Marshal(map[string]any{
		"repository_ids": []int64{r.ID},
		"permissions":    perms,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/internal/installations/%d/token", t.GatewayURL, r.InstallationID), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+t.Secret)
	req.Header.Set("Content-Type", "application/json")
	res, err := t.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("github: token: %w", err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return "", ErrNoInstallation
	case res.StatusCode != http.StatusOK:
		// 502: GitHub refused, typically the Issues permission isn't accepted yet
		return "", &APIError{Status: res.StatusCode, Message: "gateway refused token: " + readMsg(res.Body)}
	}
	var tok token
	if err := json.NewDecoder(res.Body).Decode(&tok); err != nil {
		return "", err
	}
	if t.cache == nil {
		t.cache = map[Repo]token{}
	}
	t.cache[r] = tok
	return tok.Token, nil
}

// Forget drops a cached token (after GitHub answered 401).
func (t *Tokens) Forget(r Repo) {
	t.mu.Lock()
	delete(t.cache, r)
	t.mu.Unlock()
}

// ---- client

type Client struct {
	API    string // https://api.github.com
	HTTP   *http.Client
	Tokens *Tokens
}

// APIError is a non-2xx answer. RetryAfter is set for rate limits.
type APIError struct {
	Status     int
	Message    string
	RetryAfter time.Duration
}

func (e *APIError) Error() string { return fmt.Sprintf("github: %d %s", e.Status, e.Message) }

// Status returns the HTTP status of an APIError, else 0.
func Status(err error) int {
	var e *APIError
	if errors.As(err, &e) {
		return e.Status
	}
	return 0
}

type Label struct {
	Name  string `json:"name"`
	Color string `json:"color"` // rrggbb, no '#'
}

type Issue struct {
	Number      int       `json:"number"`
	NodeID      string    `json:"node_id"`
	Title       string    `json:"title"`
	Body        *string   `json:"body"`
	State       string    `json:"state"` // open | closed
	Labels      []Label   `json:"labels"`
	UpdatedAt   time.Time `json:"updated_at"`
	HTMLURL     string    `json:"html_url"`
	PullRequest *struct{} `json:"pull_request"` // set → it's a PR, not an issue
}

// PullRequest is the part of a pull_request webhook payload the board uses.
type PullRequest struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	HTMLURL   string    `json:"html_url"`
	State     string    `json:"state"` // open | closed
	Merged    bool      `json:"merged"`
	UpdatedAt time.Time `json:"updated_at"`
	// MergeCommitSHA is the merge (or squash/rebase) commit once merged;
	// before that GitHub fills it with a test merge, so read it only when
	// Merged.
	MergeCommitSHA string `json:"merge_commit_sha"`
	MergedBy       *struct {
		Login string `json:"login"`
	} `json:"merged_by"` // null until merged
	Head struct {
		Ref string `json:"ref"`
	} `json:"head"`
}

// Merger is the login of whoever merged the PR; "" when unknown.
func (pr PullRequest) Merger() string {
	if pr.MergedBy == nil {
		return ""
	}
	return pr.MergedBy.Login
}

// Deployment is the part of a deployment / deployment_status webhook the
// release lifecycle uses (OSF-128).
type Deployment struct {
	ID          int64  `json:"id"`
	SHA         string `json:"sha"`
	Environment string `json:"environment"`
}

// DeploymentStatus: state is success | failure | error | inactive | pending
// | queued | in_progress.
type DeploymentStatus struct {
	State          string `json:"state"`
	Environment    string `json:"environment"`
	EnvironmentURL string `json:"environment_url"`
	TargetURL      string `json:"target_url"`
	LogURL         string `json:"log_url"`
}

// CheckSuite is the part of a check_suite webhook the quality stage uses.
// PullRequests lists PRs in the same repo whose head is this suite's SHA.
type CheckSuite struct {
	HeadBranch   string    `json:"head_branch"` // "" when GitHub sends null; a fork's branch can share a name with ours
	HeadSHA      string    `json:"head_sha"`
	Status       string    `json:"status"`     // queued | in_progress | completed
	Conclusion   *string   `json:"conclusion"` // success | failure | … ; null until completed
	UpdatedAt    time.Time `json:"updated_at"`
	App          CheckApp  `json:"app"`
	PullRequests []CheckPR `json:"pull_requests"`
}

// CheckRun is one job of a suite (lint, tests, a scanner): what the quality
// stage sorts into static and dynamic. It has no updated_at: completed_at,
// else started_at, orders its events.
type CheckRun struct {
	Name         string     `json:"name"`
	HeadSHA      string     `json:"head_sha"`
	Status       string     `json:"status"`
	Conclusion   *string    `json:"conclusion"`
	HTMLURL      string     `json:"html_url"`
	StartedAt    time.Time  `json:"started_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	App          CheckApp   `json:"app"`
	PullRequests []CheckPR  `json:"pull_requests"`
	CheckSuite   struct {
		HeadBranch string `json:"head_branch"` // webhooks only
	} `json:"check_suite"`
}

type CheckApp struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type CheckPR struct {
	Number int `json:"number"`
}

// Review is the part of a pull_request_review webhook the quality stage uses.
type Review struct {
	State   string  `json:"state"` // approved | changes_requested | commented
	Body    *string `json:"body"`
	HTMLURL string  `json:"html_url"`
	User    struct {
		Login string `json:"login"`
	} `json:"user"`
}

// IssuePatch: nil fields are not sent. Labels replaces the whole set.
type IssuePatch struct {
	Title  *string   `json:"title,omitempty"`
	Body   *string   `json:"body,omitempty"`
	State  *string   `json:"state,omitempty"`
	Labels *[]string `json:"labels,omitempty"`
}

func (c *Client) GetIssue(ctx context.Context, r Repo, number int) (Issue, error) {
	var is Issue
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d/issues/%d", r.ID, number), nil, &is)
	return is, err
}

func (c *Client) CreateIssue(ctx context.Context, r Repo, p IssuePatch) (Issue, error) {
	var is Issue
	err := c.do(ctx, r, http.MethodPost, fmt.Sprintf("/repositories/%d/issues", r.ID), p, &is)
	return is, err
}

func (c *Client) UpdateIssue(ctx context.Context, r Repo, number int, p IssuePatch) (Issue, error) {
	var is Issue
	err := c.do(ctx, r, http.MethodPatch, fmt.Sprintf("/repositories/%d/issues/%d", r.ID, number), p, &is)
	return is, err
}

// EnsureLabel creates a label with this colour unless it exists (422).
// Labels GitHub creates implicitly on PATCH get a default grey instead.
func (c *Client) EnsureLabel(ctx context.Context, r Repo, l Label) error {
	err := c.do(ctx, r, http.MethodPost, fmt.Sprintf("/repositories/%d/labels", r.ID), l, nil)
	if Status(err) == http.StatusUnprocessableEntity {
		return nil
	}
	return err
}

// ListIssues returns issues (not PRs) with state "open" | "closed" | "all",
// updated at or after since (zero = all), following pagination.
func (c *Client) ListIssues(ctx context.Context, r Repo, state string, since time.Time) ([]Issue, error) {
	path := fmt.Sprintf("/repositories/%d/issues?state=%s&per_page=100&sort=updated&direction=asc", r.ID, state)
	if !since.IsZero() {
		path += "&since=" + since.UTC().Format(time.RFC3339)
	}
	var all []Issue
	for url := c.API + path; url != ""; {
		var page []Issue
		next, err := c.doURL(ctx, r, http.MethodGet, url, nil, &page)
		if err != nil {
			return nil, err
		}
		for _, is := range page {
			if is.PullRequest == nil {
				all = append(all, is)
			}
		}
		url = next
	}
	return all, nil
}

// ---- pull requests (auto-merge, OSF-30)

// Pull is the part of GET /pulls/{n} auto-merge reads.
type Pull struct {
	State string `json:"state"`
	Draft bool   `json:"draft"`
	User  struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref  string `json:"ref"`
		Repo struct {
			DefaultBranch string `json:"default_branch"`
		} `json:"repo"`
	} `json:"base"`
}

type PullReview struct {
	State string `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED | PENDING
	User  struct {
		Login string `json:"login"`
	} `json:"user"`
}

// MaxPullFiles: GitHub lists at most 3000 files of a PR.
const MaxPullFiles = 3000

// ErrTooManyFiles: the PR's file list is truncated, so it can't be judged.
var ErrTooManyFiles = errors.New("github: PR changes more files than GitHub lists")

func (c *Client) GetPull(ctx context.Context, r Repo, number int) (Pull, error) {
	var p Pull
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d/pulls/%d", r.ID, number), nil, &p)
	return p, err
}

// GetPullRequest reads a PR into the webhook's type, so the syncer can apply
// it like a pull_request event.
func (c *Client) GetPullRequest(ctx context.Context, r Repo, number int) (PullRequest, error) {
	var p PullRequest
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d/pulls/%d", r.ID, number), nil, &p)
	return p, err
}

// ListPullFiles returns every path the PR changes, renames' old paths
// included (a rename out of a protected path changes it too).
func (c *Client) ListPullFiles(ctx context.Context, r Repo, number int) ([]string, error) {
	var all []string
	n := 0
	for url := c.API + fmt.Sprintf("/repositories/%d/pulls/%d/files?per_page=100", r.ID, number); url != ""; {
		var page []struct {
			Filename         string `json:"filename"`
			PreviousFilename string `json:"previous_filename"`
		}
		next, err := c.doURL(ctx, r, http.MethodGet, url, nil, &page)
		if err != nil {
			return nil, err
		}
		n += len(page)
		for _, f := range page {
			all = append(all, f.Filename)
			if f.PreviousFilename != "" {
				all = append(all, f.PreviousFilename)
			}
		}
		url = next
	}
	if n >= MaxPullFiles {
		return nil, ErrTooManyFiles
	}
	return all, nil
}

// ListCheckRuns returns every check run of a commit (latest per name).
func (c *Client) ListCheckRuns(ctx context.Context, r Repo, sha string) ([]CheckRun, error) {
	var all []CheckRun
	for url := c.API + fmt.Sprintf("/repositories/%d/commits/%s/check-runs?filter=latest&per_page=100", r.ID, sha); url != ""; {
		var page struct {
			CheckRuns []CheckRun `json:"check_runs"`
		}
		next, err := c.doURL(ctx, r, http.MethodGet, url, nil, &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page.CheckRuns...)
		url = next
	}
	return all, nil
}

// DefaultBranch reads the name of the repo's default branch.
func (c *Client) DefaultBranch(ctx context.Context, r Repo) (string, error) {
	var out struct {
		DefaultBranch string `json:"default_branch"`
	}
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d", r.ID), nil, &out)
	return out.DefaultBranch, err
}

// BranchSHA reads the commit a branch points at.
func (c *Client) BranchSHA(ctx context.Context, r Repo, branch string) (string, error) {
	var out struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d/branches/%s", r.ID, url.PathEscape(branch)), nil, &out)
	return out.Commit.SHA, err
}

// ListReviews returns a PR's reviews, oldest first.
func (c *Client) ListReviews(ctx context.Context, r Repo, number int) ([]PullReview, error) {
	var all []PullReview
	for url := c.API + fmt.Sprintf("/repositories/%d/pulls/%d/reviews?per_page=100", r.ID, number); url != ""; {
		var page []PullReview
		next, err := c.doURL(ctx, r, http.MethodGet, url, nil, &page)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		url = next
	}
	return all, nil
}

// Compare returns how head relates to base: "identical", "ahead" (base is an
// ancestor of head), "behind" or "diverged". per_page=1 keeps the commit
// list (and the answer) small; the status covers the whole range anyway.
func (c *Client) Compare(ctx context.Context, r Repo, base, head string) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := c.do(ctx, r, http.MethodGet, fmt.Sprintf("/repositories/%d/compare/%s...%s?per_page=1", r.ID, url.PathEscape(base), url.PathEscape(head)), nil, &out)
	return out.Status, err
}

// MergePull merges the PR if its head is still sha (else GitHub answers 409).
func (c *Client) MergePull(ctx context.Context, r Repo, number int, sha, method string) error {
	return c.do(ctx, r, http.MethodPut, fmt.Sprintf("/repositories/%d/pulls/%d/merge", r.ID, number),
		map[string]string{"sha": sha, "merge_method": method}, nil)
}

func (c *Client) do(ctx context.Context, r Repo, method, path string, in, out any) error {
	_, err := c.doURL(ctx, r, method, c.API+path, in, out)
	return err
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// doURL sends one request and returns the Link rel="next" URL, if any.
// A 401 drops the cached token and retries once with a fresh one.
func (c *Client) doURL(ctx context.Context, r Repo, method, url string, in, out any) (string, error) {
	for attempt := 0; ; attempt++ {
		tok, err := c.Tokens.Token(ctx, r)
		if err != nil {
			return "", err
		}
		var body io.Reader
		if in != nil {
			b, err := json.Marshal(in)
			if err != nil {
				return "", err
			}
			body = bytes.NewReader(b)
		}
		req, err := http.NewRequestWithContext(ctx, method, url, body)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if in != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := c.HTTP.Do(req)
		if err != nil {
			return "", err
		}
		if res.StatusCode == http.StatusUnauthorized && attempt == 0 {
			res.Body.Close()
			c.Tokens.Forget(r)
			continue
		}
		defer res.Body.Close()
		if res.StatusCode/100 != 2 {
			return "", apiError(res)
		}
		next := ""
		if m := nextLink.FindStringSubmatch(res.Header.Get("Link")); m != nil {
			next = m[1]
		}
		if out == nil {
			return next, nil
		}
		return next, json.NewDecoder(res.Body).Decode(out)
	}
}

func apiError(res *http.Response) *APIError {
	e := &APIError{Status: res.StatusCode, Message: readMsg(res.Body)}
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil {
		e.RetryAfter = time.Duration(s) * time.Second
	} else if res.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			e.RetryAfter = max(time.Until(time.Unix(reset, 0)), time.Second)
		}
	}
	return e
}

func readMsg(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, 4<<10))
	var m struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b, &m) == nil && m.Message != "" {
		return m.Message
	}
	return string(bytes.TrimSpace(b))
}
