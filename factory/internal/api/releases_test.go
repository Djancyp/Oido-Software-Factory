package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestBuildReleases(t *testing.T) {
	id := func(n byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{15: n}, Valid: true} }
	out := buildReleases("OSF",
		[]store.ListReleasesRow{
			{ID: id(2), Repo: "acme/app", Sha: "bbb", PreviousSha: pgtype.Text{String: "aaa", Valid: true}},
			{ID: id(1), Repo: "acme/app", Sha: "aaa"},
		},
		[]store.ListReleaseTasksRow{{ReleaseID: id(1), TaskID: id(11), Number: 1, Title: "One"}, {ReleaseID: id(1), TaskID: id(12), Number: 2, Title: "Two"}},
		[]store.ListReleasePRsRow{{TaskID: id(11), Number: 7, Url: "https://x/7", MergedBy: "octo"}, {TaskID: id(11), Number: 8}},
	)
	if len(out) != 2 || out[0].CompareURL == nil || *out[0].CompareURL != "https://github.com/acme/app/compare/aaa...bbb" || out[1].CompareURL != nil {
		t.Fatalf("releases: %+v", out)
	}
	if out[0].Tasks == nil || len(out[0].Tasks) != 0 {
		t.Errorf("a release without tasks lists [], got %+v", out[0].Tasks)
	}
	ts := out[1].Tasks
	if len(ts) != 2 || ts[0].Key != "OSF-1" || len(ts[0].PRs) != 2 || ts[0].PRs[0].MergedBy != "octo" || ts[1].Key != "OSF-2" || ts[1].PRs == nil {
		t.Errorf("tasks: %+v", ts)
	}
}

// Against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestReleases
func TestReleases(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	one := func(out any, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var alice, eve string
	one(&alice, "INSERT INTO users (name) VALUES ('alice') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	one(&eve, "INSERT INTO users (name) VALUES ('eve') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", eve)
	q := store.New(pool)
	h := (&Server{Q: q, DB: pool}).Routes()
	get := func(user, path string, out any) int {
		t.Helper()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-User-Id", user)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
			}
		}
		return rec.Code
	}
	var owner pgtype.UUID
	if err := owner.Scan(alice); err != nil {
		t.Fatal(err)
	}
	p, err := q.CreateProject(ctx, store.CreateProjectParams{OwnerID: owner, Name: "Releases", Key: "REL"})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	base := "/projects/" + p.ID.String()

	var empty struct{ Releases []any }
	if code := get(alice, base+"/releases", &empty); code != 200 || empty.Releases == nil || len(empty.Releases) != 0 {
		t.Fatalf("no releases yet: %d %+v", code, empty)
	}
	if code := get(eve, base+"/releases", nil); code != 404 {
		t.Fatalf("non-member: %d", code)
	}

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	inst := time.Now().UnixNano()
	repo := inst + 1
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repo)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repo) // task_pull_requests references it
	var task pgtype.UUID
	one(&task, `INSERT INTO tasks (project_id, number, status_id, position, title)
		SELECT $1, 1, id, 'rV', 'Export' FROM board_statuses WHERE project_id = $1 ORDER BY position LIMIT 1 RETURNING id`, p.ID)
	for _, n := range []int{7, 8} { // 8 merged after the release: not in it
		exec(`INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at, merged_by)
			VALUES ($1, $2, $3, $4, 'pr', 'https://x/pull', 'merged', now(), 'octo')`, task, p.ID, repo, n)
	}
	rel, err := q.CreateRelease(ctx, store.CreateReleaseParams{ProjectID: p.ID, GithubRepoID: repo, DeploymentID: 1, Repo: "acme/app", Sha: "bbb", PreviousSha: pgtype.Text{String: "aaa", Valid: true}})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.AddReleaseTask(ctx, store.AddReleaseTaskParams{ID: task, ProjectID: p.ID, ReleaseID: rel, Prs: []int32{7}}); err != nil {
		t.Fatal(err)
	}

	var got struct {
		Releases []struct {
			Sha         string
			PreviousSha string `json:"previous_sha"`
			CompareURL  string `json:"compare_url"`
			Tasks       []struct {
				Key, Title string
				Prs        []struct {
					Number   int
					MergedBy string `json:"merged_by"`
				}
			}
		}
	}
	get(alice, base+"/releases", &got)
	if len(got.Releases) != 1 || got.Releases[0].Sha != "bbb" || got.Releases[0].PreviousSha != "aaa" || got.Releases[0].CompareURL == "" || len(got.Releases[0].Tasks) != 1 {
		t.Fatalf("releases: %+v", got)
	}
	if tk := got.Releases[0].Tasks[0]; tk.Key != "REL-1" || tk.Title != "Export" || len(tk.Prs) != 1 || tk.Prs[0].Number != 7 || tk.Prs[0].MergedBy != "octo" {
		t.Errorf("task: %+v", tk)
	}
	var sheet struct {
		Release *struct {
			Sha        string
			DeployedAt time.Time `json:"deployed_at"`
		}
	}
	get(alice, base+"/tasks/REL-1", &sheet)
	if sheet.Release == nil || sheet.Release.Sha != "bbb" || sheet.Release.DeployedAt.IsZero() {
		t.Errorf("task sheet: %+v", sheet)
	}
}
