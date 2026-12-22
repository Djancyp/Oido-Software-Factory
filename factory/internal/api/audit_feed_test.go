package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// GET /projects/{id}/activity: members only, newest first, cursor paging,
// catch-up with ?after, filters.
func TestActivityFeed(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(user, method, path, body string, out any) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if out != nil && rec.Code < 300 {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
		return rec.Code
	}
	var p struct{ ID string }
	if do(alice, "POST", "/projects", `{"name":"Feed"}`, &p) != 201 {
		t.Fatal("project")
	}
	defer do(alice, "DELETE", "/projects/"+p.ID, "", nil)
	P := "/projects/" + p.ID
	var b struct{ Statuses []struct{ ID string } }
	do(alice, "GET", P+"/board", "", &b)
	var task struct{ ID string }
	for i := range activityPage + 5 { // 1 project.create + 105 task.create
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", P+"/tasks", strings.NewReader(fmt.Sprintf(`{"title":"t%d","status_id":%q}`, i, b.Statuses[0].ID)))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		h.ServeHTTP(rec, req)
		json.Unmarshal(rec.Body.Bytes(), &task)
	}
	type page struct {
		Events []struct {
			ID        int64
			Action    string
			TaskKey   *string `json:"task_key"`
			ActorKind string  `json:"actor_kind"`
			ActorName string  `json:"actor_name"`
		}
		HasMore bool `json:"has_more"`
	}
	if code := do(bob, "GET", P+"/activity", "", nil); code != 404 {
		t.Fatalf("non-member: %d", code)
	}
	for _, q := range []string{"after=x", "before=0", "actor=robot", "area=TASK", "task=1", "order=up", "order=asc&before=9", "limit=0", "limit=101", "limit=abc"} {
		if code := do(alice, "GET", P+"/activity?"+q, "", nil); code != 400 {
			t.Fatalf("%s: %d", q, code)
		}
	}
	var first, second page
	do(alice, "GET", P+"/activity", "", &first)
	if len(first.Events) != activityPage || !first.HasMore || first.Events[0].Action != "task.create" ||
		first.Events[0].ID <= first.Events[1].ID || first.Events[0].ActorKind != "user" {
		t.Fatalf("first page: %d events, more %v, %+v", len(first.Events), first.HasMore, first.Events[0])
	}
	last := first.Events[len(first.Events)-1].ID
	do(alice, "GET", fmt.Sprintf("%s/activity?before=%d", P, last), "", &second)
	if len(second.Events) != 6 || second.HasMore || second.Events[5].Action != "project.create" || second.Events[0].ID >= last {
		t.Fatalf("second page: %+v", second)
	}
	var five page
	do(alice, "GET", P+"/activity?limit=5", "", &five)
	if len(five.Events) != 5 || !five.HasMore || five.Events[0].ID != first.Events[0].ID {
		t.Fatalf("limit=5: %d events, more %v", len(five.Events), five.HasMore)
	}
	// oldest first: from the start, then forward from the last id
	var up, upNext page
	do(alice, "GET", P+"/activity?order=asc", "", &up)
	if len(up.Events) != activityPage || !up.HasMore || up.Events[0].Action != "project.create" || up.Events[0].ID >= up.Events[1].ID {
		t.Fatalf("asc first page: %d events, more %v, %+v", len(up.Events), up.HasMore, up.Events[0])
	}
	do(alice, "GET", fmt.Sprintf("%s/activity?order=asc&after=%d", P, up.Events[len(up.Events)-1].ID), "", &upNext)
	if len(upNext.Events) != 6 || upNext.HasMore || upNext.Events[0].ID <= up.Events[len(up.Events)-1].ID || upNext.Events[5].ID != first.Events[0].ID {
		t.Fatalf("asc second page: %+v", upNext)
	}
	// catch-up: only what's newer than the newest seen
	top := first.Events[0].ID
	var none, caught page
	do(alice, "GET", fmt.Sprintf("%s/activity?after=%d", P, top), "", &none)
	if len(none.Events) != 0 || none.HasMore {
		t.Fatalf("nothing new: %+v", none)
	}
	do(alice, "PATCH", P+"/tasks/"+task.ID, `{"priority":"high"}`, nil)
	do(alice, "GET", fmt.Sprintf("%s/activity?after=%d", P, top), "", &caught)
	if len(caught.Events) != 1 || caught.Events[0].Action != "task.update" || caught.Events[0].TaskKey == nil {
		t.Fatalf("catch-up: %+v", caught)
	}
	// filters
	var byTask, byArea, byActor page
	do(alice, "GET", P+"/activity?task="+task.ID, "", &byTask)
	do(alice, "GET", P+"/activity?area=project", "", &byArea)
	do(alice, "GET", P+"/activity?actor=agent", "", &byActor)
	if len(byTask.Events) != 2 || len(byArea.Events) != 1 || byArea.Events[0].Action != "project.create" || len(byActor.Events) != 0 {
		t.Fatalf("filters: task %d, area %+v, agent %d", len(byTask.Events), byArea.Events, len(byActor.Events))
	}
}
