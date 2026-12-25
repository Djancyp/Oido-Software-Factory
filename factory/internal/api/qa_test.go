package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestPlaceOf(t *testing.T) {
	id := func(n byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{15: n}, Valid: true} }
	board := func(qa bool) []store.BoardStatus {
		return []store.BoardStatus{
			{ID: id(1), Category: store.StatusCategoryTodo},
			{ID: id(2), Category: store.StatusCategoryActive},
			{ID: id(3), Category: store.StatusCategoryActive, OnMerge: true},
			{ID: id(4), Category: store.StatusCategoryActive, DeployEnv: pgtype.Text{String: "staging", Valid: true}},
			{ID: id(5), Category: store.StatusCategoryActive, Qa: qa},
			{ID: id(6), Category: store.StatusCategoryDone},
		}
	}
	noMerge := board(true)
	noMerge[2].OnMerge = false
	for _, c := range []struct {
		name string
		in   []store.BoardStatus
		at   byte
		want qaPlace
	}{
		{"not started", board(true), 1, qaPlace{}},
		{"in progress", board(true), 2, qaPlace{}},
		{"merged skips staging to the qa column", board(true), 3, qaPlace{merged: true, next: id(5)}},
		{"staging", board(true), 4, qaPlace{merged: true, next: id(5)}},
		{"in the qa column", board(true), 5, qaPlace{merged: true, passed: true}},
		{"done", board(true), 6, qaPlace{}},
		{"no qa column: the next one", board(false), 3, qaPlace{merged: true, next: id(4)}},
		{"no qa column, last active", board(false), 5, qaPlace{merged: true}},
		{"no on_merge column", noMerge, 3, qaPlace{}},
		{"no on_merge column: from the deploy column", noMerge, 4, qaPlace{merged: true, next: id(5)}},
	} {
		if got := placeOf(c.in, id(c.at)); got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestQAGate
func TestQAGate(t *testing.T) {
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
	var alice, bob, eve string // owner, member, neither
	for _, u := range []*string{&alice, &bob, &eve} {
		one(u, "INSERT INTO users (name) VALUES ('qa') RETURNING id::text")
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	srv := &Server{Q: store.New(pool), DB: pool}
	people, agents := srv.Routes(), srv.AgentRoutes()
	call := func(h http.Handler, header, value, method, path, body string, want int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(header, value)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s %s: %d %q, want %d", method, path, body, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	do := func(user, method, path, body string, want int, out any) {
		t.Helper()
		call(people, "X-User-Id", user, method, path, body, want, out)
	}

	var proj struct{ ID string }
	do(alice, "POST", "/projects", `{"name":"QA gate"}`, 201, &proj)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID)
	if _, err := pool.Exec(ctx, "INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", proj.ID, bob); err != nil {
		t.Fatal(err)
	}
	P := "/projects/" + proj.ID
	col := func(name string) (id string) {
		t.Helper()
		one(&id, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND name = $2", proj.ID, name)
		return
	}
	var tok struct{ Token string }
	do(alice, "POST", P+"/agent-tokens", `{"name":"a"}`, 201, &tok)
	agent := func(path, body string, want int, out any) {
		t.Helper()
		call(agents, "Authorization", "Bearer "+tok.Token, "POST", path, body, want, out)
	}

	// refined with acceptance criteria, then merged
	var task struct {
		ID     string
		Number int
	}
	do(alice, "POST", P+"/tasks", fmt.Sprintf(`{"title":"Export","status_id":%q,"priority":"normal"}`, col("Refine")), 201, &task)
	agent("/agent/claim?role=refine", "", 200, nil)
	agent("/agent/claims/"+task.ID+"/complete", `{"summary":"Export as CSV","acceptance":["has a header row"," opens in Excel "],"blast_radius":"low"}`, 204, nil)
	T := P + "/tasks/" + task.ID
	where := func(want string) {
		t.Helper()
		var name string
		one(&name, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", task.ID)
		if name != want {
			t.Fatalf("task in %q, want %q", name, want)
		}
	}
	move := func(name string) {
		t.Helper()
		do(alice, "POST", T+"/move", fmt.Sprintf(`{"status_id":%q}`, col(name)), 200, nil)
	}
	events := func(action, detail string) (n int) {
		one(&n, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = $2 AND detail @> $3::jsonb", task.ID, action, detail)
		return
	}
	type criterion struct {
		Ord  int
		Text string
		Done bool
	}
	acceptance := func() []criterion {
		t.Helper()
		var d struct{ Acceptance []criterion }
		do(bob, "GET", fmt.Sprintf("%s/tasks/%d", P, task.Number), "", 200, &d)
		return d.Acceptance
	}
	if a := acceptance(); len(a) != 2 || a[0] != (criterion{1, "has a header row", false}) || a[1] != (criterion{2, "opens in Excel", false}) {
		t.Fatalf("acceptance: %+v", a)
	}
	do(bob, "POST", T+"/qa", `{"result":"pass"}`, 409, nil) // not merged yet
	move("Merged")

	// non-members see nothing; bad input
	do(eve, "POST", T+"/qa", `{"result":"pass"}`, 404, nil)
	do(eve, "POST", T+"/release", ``, 404, nil)
	do(eve, "PUT", T+"/acceptance/1", `{"done":true}`, 404, nil)
	for _, bad := range []string{`{}`, `{"result":"maybe"}`, `{"result":"fail"}`, `{"result":"fail","note":" "}`, `{"result":"fail","note":"x","override":"y"}`} {
		do(bob, "POST", T+"/qa", bad, 400, nil)
	}
	do(bob, "PUT", T+"/acceptance/1", `{}`, 400, nil)
	do(bob, "PUT", T+"/acceptance/3", `{"done":true}`, 404, nil)
	do(bob, "POST", T+"/release", ``, 409, nil) // QA first

	// unticked criteria hold the pass; only the owner overrides
	do(bob, "PUT", T+"/acceptance/1", `{"done":true}`, 204, nil)
	do(bob, "POST", T+"/qa", `{"result":"pass"}`, 422, nil)
	do(alice, "POST", T+"/qa", `{"result":"pass"}`, 422, nil)
	do(bob, "POST", T+"/qa", `{"result":"pass","override":"no Excel here"}`, 403, nil)
	where("Merged")

	// fail: back to the coding queue, criteria unticked, the note in the next claim
	do(bob, "POST", T+"/qa", `{"result":"fail","note":"The header row is missing"}`, 200, nil)
	where("Ready for agents")
	if a := acceptance(); len(a) != 2 || a[0].Done {
		t.Fatalf("criteria after a fail: %+v", a)
	}
	if events("task.qa", `{"result":"fail","note":"The header row is missing"}`) != 1 {
		t.Fatal("the failed QA isn't recorded")
	}
	if failed, err := srv.Q.QAFailed(ctx, uid(t, task.ID)); err != nil || !failed {
		t.Fatalf("QAFailed after a fail: %v %v", failed, err)
	}
	var claim struct {
		Task     struct{ ID string }
		Feedback []struct{ Source, Summary string }
	}
	agent("/agent/claim", "", 200, &claim)
	if claim.Task.ID != task.ID || len(claim.Feedback) != 1 || claim.Feedback[0].Source != "qa" || !strings.Contains(claim.Feedback[0].Summary, "The header row is missing") {
		t.Fatalf("claim after a failed QA: %+v", claim)
	}
	agent("/agent/claims/"+task.ID+"/complete", `{"summary":"fixed"}`, 204, nil)
	move("Merged")

	// all ticked: Merged → QA passed → Released
	do(bob, "PUT", T+"/acceptance/1", `{"done":true}`, 204, nil)
	do(bob, "PUT", T+"/acceptance/2", `{"done":true}`, 204, nil)
	do(bob, "POST", T+"/qa", `{"result":"pass","note":"checked by hand"}`, 200, nil)
	where("QA passed")
	if events("task.qa", `{"result":"pass","note":"checked by hand"}`) != 1 {
		t.Fatal("the passed QA isn't recorded")
	}
	do(bob, "POST", T+"/qa", `{"result":"pass"}`, 409, nil) // already
	do(alice, "PATCH", P, `{"close_on":"merge"}`, 200, nil)
	do(bob, "POST", T+"/release", ``, 409, nil)
	do(alice, "PATCH", P, `{"close_on":"manual"}`, 200, nil)
	var completed bool
	one(&completed, "SELECT completed_at IS NOT NULL FROM tasks WHERE id = $1", task.ID)
	if completed {
		t.Fatal("done before the release")
	}
	do(bob, "POST", T+"/release", ``, 200, nil)
	where("Released")
	one(&completed, "SELECT completed_at IS NOT NULL FROM tasks WHERE id = $1", task.ID)
	if !completed || events("task.release", `{}`) != 1 {
		t.Fatal("release not completed or not recorded")
	}

	// the owner's override is recorded with its reason
	move("Merged")
	do(bob, "PUT", T+"/acceptance/2", `{"done":false}`, 204, nil)
	do(alice, "POST", T+"/qa", `{"result":"pass","override":"Excel is out of scope"}`, 200, nil)
	where("QA passed")
	if events("task.qa", `{"override":"Excel is out of scope","unticked":1}`) != 1 {
		t.Fatal("override not recorded")
	}

	// fails count toward the round cap: the 4th parks it for a person
	for i := 2; i <= 4; i++ {
		where(map[bool]string{true: "QA passed", false: "Merged"}[i == 2])
		do(bob, "POST", T+"/qa", `{"result":"fail","note":"still broken"}`, 200, nil)
		if i < 4 {
			where("Ready for agents")
			move("Merged")
		}
	}
	where("To do")
	var actionable bool
	one(&actionable, "SELECT actionable FROM tasks WHERE id = $1", task.ID)
	if actionable {
		t.Fatal("parked task still actionable")
	}

	// the qa flag: active columns only, one per project
	do(alice, "PATCH", P+"/statuses/"+col("Released"), `{"qa":true}`, 400, nil)
	do(alice, "PATCH", P+"/statuses/"+col("On staging"), `{"qa":true}`, 200, nil)
	var flagged string
	one(&flagged, "SELECT string_agg(name, ',') FROM board_statuses WHERE project_id = $1 AND qa", proj.ID)
	if flagged != "On staging" {
		t.Fatalf("qa columns: %q", flagged)
	}
}

func uid(t *testing.T, s string) (id pgtype.UUID) {
	t.Helper()
	if err := id.Scan(s); err != nil {
		t.Fatal(err)
	}
	return id
}
