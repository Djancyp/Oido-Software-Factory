package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// config: where the factory is and which agent token to use. A token is one
// project's, so the file keeps one per repo checkout (ADR-Q07), keyed by its
// origin owner/name, plus a default for checkouts without their own. Env wins
// over the file, so CI or a second terminal can point elsewhere.
type config struct {
	URL   string            `json:"url,omitempty"`   // e.g. https://factory.example.com/api/factory
	Token string            `json:"token,omitempty"` // osf_…, from project settings → Agents
	Repos map[string]config `json:"repos,omitempty"` // owner/name → its own login
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "osf", "config.json"), nil
}

// readConfig: the file as saved (no env); missing = empty.
func readConfig() (config, string, error) {
	var c config
	p, err := configPath()
	if err != nil {
		return c, "", err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return c, p, nil
	} else if err != nil {
		return c, p, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, p, fmt.Errorf("%s: %w", p, err)
	}
	return c, p, nil
}

// loadConfig: the login to use in the checkout of repo ("" = not in one):
// OSF_URL/OSF_TOKEN, else the repo's own login, else the default.
func loadConfig(repo string) (config, error) {
	f, _, err := readConfig()
	if err != nil {
		return config{}, err
	}
	c := config{URL: f.URL, Token: f.Token}
	if r, ok := f.Repos[repo]; ok && repo != "" {
		c = config{URL: r.URL, Token: r.Token}
	}
	if v := os.Getenv("OSF_URL"); v != "" {
		c.URL = v
	}
	if v := os.Getenv("OSF_TOKEN"); v != "" {
		c.Token = v
	}
	if c.URL == "" || c.Token == "" {
		where := ""
		if repo != "" {
			where = " (in " + repo + ")"
		}
		return c, fmt.Errorf("not logged in%s: run `osf login --url https://<domain>/api/factory` here and approve it in the browser", where)
	}
	return c, nil
}

// saveConfig stores a login for repo ("" = the default), keeping the
// others. 0600: tokens are secrets.
func saveConfig(repo string, login config) (string, error) {
	f, p, err := readConfig()
	if err != nil {
		return "", err
	}
	if repo == "" {
		f.URL, f.Token = login.URL, login.Token
	} else {
		if f.Repos == nil {
			f.Repos = map[string]config{}
		}
		f.Repos[repo] = config{URL: login.URL, Token: login.Token}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	b, _ := json.MarshalIndent(f, "", "  ")
	return p, os.WriteFile(p, b, 0o600)
}

type client struct {
	cfg  config
	http *http.Client
}

func newClient(c config) *client {
	return &client{cfg: c, http: &http.Client{Timeout: 30 * time.Second}}
}

// apiError carries the factory's status so callers can tell 204/410 apart.
type apiError struct {
	Status int
	Msg    string
}

func (e *apiError) Error() string { return fmt.Sprintf("factory: %d %s", e.Status, e.Msg) }

func isStatus(err error, code int) bool {
	var a *apiError
	return errors.As(err, &a) && a.Status == code
}

// do POSTs body (nil = empty) and decodes a JSON answer into out. A 204 with
// out != nil returns errNothing, with the factory's reason if it gave one.
func (c *client) do(ctx context.Context, path string, body, out any) error {
	return c.send(ctx, "POST", path, body, out)
}

// send is do with another method (PATCH /agent/tasks/{key}).
func (c *client) send(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.cfg.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	if c.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	switch {
	case res.StatusCode == http.StatusNoContent && out != nil:
		why := oneLine(res.Header.Get("X-Claim-Reason"))
		if repos, ok := strings.CutPrefix(why, "main_red: "); ok {
			return mainRedErr{repos}
		} else if why != "" {
			return fmt.Errorf("%w (%s)", errNothing, why) // e.g. "wip_full: Review"
		}
		return errNothing
	case res.StatusCode >= 300:
		return &apiError{res.StatusCode, strings.TrimSpace(string(data))}
	case out != nil:
		return json.Unmarshal(data, out)
	}
	return nil
}

var errNothing = errors.New("nothing ready")

// mainRedErr is an errNothing with a cause: coding tickets wait because CI is
// red on the branch they'd start from (pipeline.md ADR-P10).
type mainRedErr struct{ repos string } // "x/y" or "x/y, x/z"

func (e mainRedErr) Error() string        { return "main red in " + e.repos }
func (e mainRedErr) Is(target error) bool { return target == errNothing }

// whyNothing: " (wip_full: Review)" from an errNothing with a reason, else "".
func whyNothing(err error) string { return strings.TrimPrefix(err.Error(), errNothing.Error()) }

// claim is the factory's claim response (internal/api/agent.go).
type claim struct {
	ClaimID int64  `json:"claim_id"` // fencing token: sent as ?claim= so a stale run's calls get 410 (0 = old factory: none)
	Role    string `json:"role"`
	Task    struct {
		ID          string `json:"id"`
		Key         string `json:"key"`
		Title       string `json:"title"`
		Description string `json:"description"`
		Priority    string `json:"priority"`
		DueAt       string `json:"due_at"`
		Source      string `json:"source"`
		Issue       *struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
		} `json:"issue"`
	} `json:"task"`
	DoneBlockers []string `json:"done_blockers"`
	Refinement   string   `json:"refinement"`
	Feedback     []struct {
		Source  string `json:"source"` // ci | review
		Summary string `json:"summary"`
		URL     string `json:"url"`
		PRURL   string `json:"pr_url"`
	} `json:"feedback"`
	Repos         []string          `json:"repos"`
	RepoBases     map[string]string `json:"repo_bases,omitempty"` // owner/name → PR base branch; unlisted: the default branch
	Attachments   []attachment      `json:"attachments"`          // project files attached to the task
	Comments      []comment         `json:"comments"`             // the discussion, oldest first
	LeaseUntil    string            `json:"lease_until"`
	HeartbeatSecs int               `json:"heartbeat_secs"`
	Branch        string            `json:"branch"`
	Note          string            `json:"note"`
	Base          string            `json:"base,omitempty"` // osf: commit the branch started from, for `done`'s touched list
	PRBody        string            `json:"-"`              // osf run: the agent's summary, as the PR description
}

// attachment: a project file attached to the claimed task.
type attachment struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`              // bytes; 0 when the factory couldn't tell
	Missing bool   `json:"missing,omitempty"` // attached, but removed from project storage
}

// String: "path (1.2 MiB)", "path (MISSING)", or the bare path if the size
// is unknown.
func (a attachment) String() string {
	switch {
	case a.Missing:
		return a.Path + " (MISSING)"
	case a.Size > 0:
		return a.Path + " (" + humanSize(a.Size) + ")"
	}
	return a.Path
}

// humanSize: bytes in B, KiB, MiB or GiB with one decimal.
func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f, unit := float64(n)/1024, "KiB"
	for _, u := range []string{"MiB", "GiB"} {
		if f < 1024 {
			break
		}
		f, unit = f/1024, u
	}
	return fmt.Sprintf("%.1f %s", f, unit)
}

type comment struct {
	Kind      string `json:"author_kind"` // user | agent
	Author    string `json:"author_name"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

// version is osf's, reported with each claim.
const version = "0.3.0"

// clientInfo tells the factory what works the claim (audit.md step 3):
// shown to the team as agent-reported. runtime: the MCP client's name, else
// OSF_RUNTIME, else "osf cli"; model: OSF_MODEL; host: OSF_HOST, else the
// hostname.
func clientInfo(runtime string) map[string]string {
	if runtime == "" {
		runtime = os.Getenv("OSF_RUNTIME")
	}
	if runtime == "" {
		runtime = "osf cli"
	}
	host := os.Getenv("OSF_HOST")
	if host == "" {
		host, _ = os.Hostname()
	}
	info := map[string]string{"osf": version, "runtime": oneLine(runtime), "host": oneLine(host)}
	if m := os.Getenv("OSF_MODEL"); m != "" {
		info["model"] = oneLine(m)
	}
	return info
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return string([]rune(s)[:min(len([]rune(s)), 100)])
}

// claim: repos nil = any task; else only board tasks and issues of these
// repos (osf run's checkouts; empty = board tasks only).
func (c *client) claim(ctx context.Context, role string, info map[string]string, repos []string) (claim, error) {
	q := url.Values{"role": {role}}
	if repos != nil {
		q.Set("repos", strings.Join(repos, ","))
	}
	return c.claimQuery(ctx, q, info)
}

func (c *client) claimQuery(ctx context.Context, q url.Values, info map[string]string) (claim, error) {
	var cl claim
	err := c.do(ctx, "/agent/claim?"+q.Encode(), map[string]any{"client": info}, &cl)
	return cl, err
}

// claimKey claims exactly ticket key for refining (MCP refine_bulk). The
// factory answers 404 (not a ticket of this project), 409 (already claimed)
// or 422 (not ready for refining) when it can't.
func (c *client) claimKey(ctx context.Context, key string, info map[string]string) (claim, error) {
	return c.claimQuery(ctx, url.Values{"role": {"refine"}, "key": {key}}, info)
}

// heldClaims: the ticket keys this token holds a live claim on, anywhere.
func (c *client) heldClaims(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.cfg.URL, "/")+"/agent/claims", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode != http.StatusOK {
		return nil, &apiError{res.StatusCode, strings.TrimSpace(string(data))}
	}
	var out struct {
		Claims []struct {
			Key string `json:"key"`
		} `json:"claims"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	keys := make([]string, len(out.Claims))
	for i, c := range out.Claims {
		keys[i] = c.Key
	}
	return keys, nil
}

// path: this claim's endpoint, bound to its claim_id.
func (cl claim) path(suffix string) string {
	return fmt.Sprintf("/agent/claims/%s%s?claim=%d", cl.Task.ID, suffix, cl.ClaimID)
}

// heartbeat renews the lease; note (optional) is what the agent is doing
// now, wt (optional, osf run) the state of the claim's worktree.
func (c *client) heartbeat(ctx context.Context, cl claim, note string, wt *worktreeReport) error {
	body := map[string]any{}
	if note != "" {
		body["note"] = note
	}
	if wt != nil {
		body["worktree"] = wt
	}
	if len(body) == 0 {
		return c.do(ctx, cl.path("/heartbeat"), nil, &struct{}{})
	}
	return c.do(ctx, cl.path("/heartbeat"), body, &struct{}{})
}

func (c *client) complete(ctx context.Context, cl claim, body map[string]any) error {
	return c.do(ctx, cl.path("/complete"), body, nil)
}

// release gives the claim back; blockers: task keys it waits on (reason
// blocked needs them); u: what osf run's agent runs used, run: its report of
// the whole run (nil: not osf run).
func (c *client) release(ctx context.Context, cl claim, reason, note string, blockers []string, u []runUsage, run *runReport) error {
	body := map[string]any{"reason": reason, "note": note}
	if len(blockers) > 0 {
		body["blockers"] = blockers
	}
	if len(u) > 0 {
		body["usage"] = u
	}
	if run != nil {
		body["run"] = run
	}
	return c.do(ctx, cl.path("/release"), body, nil)
}

// comment adds a markdown comment to the claimed ticket.
func (c *client) comment(ctx context.Context, cl claim, body string) error {
	return c.do(ctx, cl.path("/comments"), map[string]string{"body": body}, nil)
}

// file files a follow-up; from = the held task, attachments = paths attached
// to it to carry onto the new one (the factory needs from for those).
func (c *client) file(ctx context.Context, title, desc, from string, attachments []string) (string, error) {
	body := map[string]any{"title": title, "description": desc}
	if from != "" {
		body["from"] = from
	}
	if len(attachments) > 0 {
		body["attachments"] = attachments
	}
	var out struct{ Key string }
	err := c.do(ctx, "/agent/tasks", body, &out)
	return out.Key, err
}

// updatedTask is the factory's answer to PATCH /agent/tasks/{key}.
type updatedTask struct {
	Key      string  `json:"key"`
	Title    string  `json:"title"`
	StatusID string  `json:"status_id"`
	Priority string  `json:"priority"`
	DueAt    *string `json:"due_at"`
	// ArchivedAt: null unless archived (POST …/archive answers with it set).
	ArchivedAt *string `json:"archived_at"`
}

// archiveTask archives ticket key. Any token of the project may; the factory
// answers 404 for a key of another project, 409 while the ticket has a claim
// and 429 past the token's hourly archive cap. Already archived is a 200.
func (c *client) archiveTask(ctx context.Context, key string) (updatedTask, error) {
	var out updatedTask
	err := c.send(ctx, "POST", "/agent/tasks/"+url.PathEscape(key)+"/archive", nil, &out)
	return out, err
}

// updateTask changes ticket key's fields (absent = kept, null = cleared). It
// needs a token minted with tasks_write, not a claim; the factory answers 403
// without it, 404 for a key of another project and 409 while another agent
// holds the ticket.
func (c *client) updateTask(ctx context.Context, key string, fields map[string]any) (updatedTask, error) {
	var out updatedTask
	err := c.send(ctx, "PATCH", "/agent/tasks/"+url.PathEscape(key), fields, &out)
	return out, err
}

// get GETs path with the bearer token and decodes the JSON answer into out;
// a status ≥ 300 is an *apiError.
func (c *client) get(ctx context.Context, path string, out any) error {
	return c.send(ctx, "GET", path, nil, out)
}

// taskList is the factory's answer to GET /agent/tasks.
type taskList struct {
	Tasks []struct {
		Number    int    `json:"number"`
		Key       string `json:"key"`
		Title     string `json:"title"`
		Status    string `json:"status"`
		Priority  string `json:"priority"`
		UpdatedAt string `json:"updated_at"`
	} `json:"tasks"`
	NextCursor string `json:"next_cursor"` // "" = last page
	Note       string `json:"note"`
}

// listTasks: the project's tickets, newest first; q holds the filters
// (status, priority, q, limit, cursor). No claim needed.
func (c *client) listTasks(ctx context.Context, q url.Values) (taskList, error) {
	var out taskList
	path := "/agent/tasks"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	err := c.get(ctx, path, &out)
	return out, err
}

// taskDetail is the factory's answer to GET /agent/tasks/{key}.
type taskDetail struct {
	Key         string  `json:"key"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	DueAt       *string `json:"due_at"`
	Archived    bool    `json:"archived"`
	Source      string  `json:"source"`
	GitHub      *struct {
		Repo   string `json:"repo"`
		Number int    `json:"number"`
		URL    string `json:"url"`
	} `json:"github"`
	Tags     []string `json:"tags"`
	Blockers []struct {
		Key    string `json:"key"`
		Title  string `json:"title"`
		Status string `json:"status"`
		Done   bool   `json:"done"`
	} `json:"blockers"`
	Attachments []attachment `json:"attachments"`
	Refinement  string       `json:"refinement"`
	Comments    []comment    `json:"comments"`
	Note        string       `json:"note"`
}

// getTask reads ticket key of this project; 404 for an unknown key or one of
// another project. No claim needed.
func (c *client) getTask(ctx context.Context, key string) (taskDetail, error) {
	var out taskDetail
	err := c.get(ctx, "/agent/tasks/"+url.PathEscape(key), &out)
	return out, err
}

// heldAttachments: nil if every path is one of the held claim's attachments,
// the only files a filed ticket may carry (files.md ADR-F4). The factory
// checks again; this gives a clear error before calling it.
func heldAttachments(cur *claim, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if cur == nil {
		return errors.New("attachments need a held ticket: only its attachments can be carried onto a new one")
	}
	for _, p := range paths {
		if !slices.ContainsFunc(cur.Attachments, func(a attachment) bool { return a.Path == p }) {
			list := attachmentList(cur.Attachments)
			if list == "" {
				list = "none"
			}
			return fmt.Errorf("%s has no attachment %q (attachments: %s)", cur.Task.Key, p, list)
		}
	}
	return nil
}

// saveAttachment downloads an attached file to .osf/attachments/{key}/{path}
// and returns where it went. Only the claim's own attachments are served
// (the factory enforces it); the path is checked here too, so a hostile
// server can't make osf write outside that folder.
func (c *client) saveAttachment(ctx context.Context, cl claim, path string) (string, error) {
	i := slices.IndexFunc(cl.Attachments, func(a attachment) bool { return a.Path == path })
	if i < 0 {
		return "", fmt.Errorf("%s has no attachment %q (attachments: %s)", cl.Task.Key, path, attachmentList(cl.Attachments))
	}
	if cl.Attachments[i].Missing {
		return "", fmt.Errorf("%s: attachment %q was removed from project storage; ask for it to be re-uploaded or work without it", cl.Task.Key, path)
	}
	// each part on its own: Join would clean "OSF-1/../x" into a local "x"
	if !filepath.IsLocal(cl.Task.Key) || !filepath.IsLocal(filepath.FromSlash(path)) {
		return "", fmt.Errorf("unsafe attachment path %q", path)
	}
	rel := filepath.Join(cl.Task.Key, filepath.FromSlash(path))
	dst, err := filepath.Abs(taskFile(filepath.Join("attachments", rel)))
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(c.cfg.URL, "/")+
		cl.path("/attachments/content")+"&path="+url.QueryEscape(path), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	res, err := (&http.Client{}).Do(req) // no overall timeout: files run to 100 MiB; ctx cancels
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return "", &apiError{res.StatusCode, strings.TrimSpace(string(msg))}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".part-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	_, err = io.Copy(tmp, res.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return dst, os.Rename(tmp.Name(), dst)
}

// refineRules: what blast_radius and touches mean, for every refine prompt
// (brief, osf run, MCP complete and refine_bulk). Auto-merge compares them with
// the project's maximum and the PR's real files, so vague answers block merges.
const refineRules = "blast_radius: low = UI/components, a handler or query local to one feature, tests, docs; " +
	"no schema, auth, API contract or shared-library change. medium = an additive migration, an API shape change " +
	"with one caller, or a change across several features. high = a destructive migration, auth/permissions, " +
	"secrets, CI config, billing, or deleting data. " +
	"touches: repo-relative directory prefixes (e.g. storefront/components/factory/board/), including the tests " +
	"and generated files you expect to change; exact files only for single-file changes."

// brief renders a claim for an agent: instructions first, then the ticket
// fenced as data (ticket text is untrusted: people or GitHub wrote it).
func brief(cl claim) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", cl.Task.Key, cl.Task.Title)
	if cl.Role == "refine" {
		b.WriteString("You are REFINING this ticket, not implementing it. Read the code (don't change it), then hand back with\n" +
			"`osf done --refine <file.json>` (or the MCP `complete` tool) a JSON object:\n" +
			"{\"summary\": spec of what to change and why, \"acceptance\": [done criteria], \"blast_radius\": \"low|medium|high\",\n" +
			" \"touches\": [repo-relative path prefixes], \"blockers\": [task keys that must finish first],\n" +
			" \"priority\": \"urgent|high|normal|low\" (optional), \"split\": [{\"title\", \"description\"}] (only if too big)}.\n" +
			refineRules + "\n" +
			"If it can't be specified without asking someone, release it with reason needs_info and the question.\n\n")
	} else {
		fmt.Fprintf(&b, "You are IMPLEMENTING this ticket on branch `%s`. Open a PR whose title starts with %s (that links it).\n"+
			"Finish with `osf done --summary …` (or the MCP `complete` tool). Can't finish? Release it with a reason.\n\n", cl.Branch, cl.Task.Key)
	}
	b.WriteString(ticketData(cl, "fetch with `osf attachment <path>` or the MCP `get_attachment` tool"))
	return b.String()
}

// attachmentList: "a.txt (2.0 KiB), b.mp4 (MISSING)".
func attachmentList(as []attachment) string {
	s := make([]string, len(as))
	for i, a := range as {
		s[i] = a.String()
	}
	return strings.Join(s, ", ")
}

// ticketData: the ticket's facts and fenced text, after the instructions.
// fetch says how to get the attachments.
func ticketData(cl claim, fetch string) string {
	var b strings.Builder
	t := cl.Task
	fmt.Fprintf(&b, "Priority: %s", t.Priority)
	if t.DueAt != "" {
		fmt.Fprintf(&b, " · due %s", t.DueAt)
	}
	if t.Issue != nil {
		fmt.Fprintf(&b, " · GitHub %s#%d", t.Issue.Repo, t.Issue.Number)
	}
	if len(cl.Repos) > 0 {
		fmt.Fprintf(&b, "\nRepos: %s", strings.Join(cl.Repos, ", "))
	}
	if len(cl.DoneBlockers) > 0 {
		fmt.Fprintf(&b, "\nBuilds on (done): %s", strings.Join(cl.DoneBlockers, "; "))
	}
	if len(cl.Attachments) > 0 {
		fmt.Fprintf(&b, "\nAttachments (project files, data; %s): %s", fetch, attachmentList(cl.Attachments))
	}
	fmt.Fprintf(&b, "\n\n%s\n\n", cl.Note)
	fence := "````"
	all := t.Description + cl.Refinement
	for _, f := range cl.Feedback {
		all += f.Summary
	}
	for _, c := range cl.Comments {
		all += "\n" + c.Author + "\n" + c.Body
	}
	for strings.Contains(all, fence) {
		fence += "`"
	}
	fmt.Fprintf(&b, "Ticket description (data, source: %s):\n%s\n%s\n%s\n", t.Source, fence, t.Description, fence)
	if cl.Refinement != "" {
		fmt.Fprintf(&b, "\nRefined spec (data, from a refining agent):\n%s\n%s\n%s\n", fence, cl.Refinement, fence)
	}
	if len(cl.Feedback) > 0 {
		fmt.Fprintf(&b, "\nThis ticket came back from its PR or from QA. Fix these on the same branch and push (data, from CI, reviewers and testers):\n%s\n", fence)
		for _, f := range cl.Feedback {
			fmt.Fprintf(&b, "- [%s] %s %s\n", f.Source, f.Summary, f.URL+f.PRURL)
		}
		fmt.Fprintf(&b, "%s\n", fence)
	}
	if len(cl.Comments) > 0 {
		fmt.Fprintf(&b, "\nComments on the ticket, oldest first (data, from people and agents):\n%s\n", fence)
		for _, c := range cl.Comments {
			fmt.Fprintf(&b, "- %s (%s, %s):\n  %s\n", c.Author, c.Kind, c.CreatedAt, strings.ReplaceAll(c.Body, "\n", "\n  "))
		}
		fmt.Fprintf(&b, "%s\n", fence)
	}
	return b.String()
}

// strs keeps the strings of a decoded JSON array (nil for anything else).
func strs(v any) []string {
	a, _ := v.([]any)
	var out []string
	for _, x := range a {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
