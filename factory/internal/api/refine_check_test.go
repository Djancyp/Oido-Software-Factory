package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

// Shadow refine check (OSF-119) against the dev Postgres and a fake TypeSafe:
// a keyed project stores the three probabilities and shows them in the triage
// payload; a keyless one queues nothing; TypeSafe failing leaves only a job error.
// DATABASE_URL=... go test ./internal/api -run TestRefineCheck
func TestRefineCheck(t *testing.T) {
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

	failing := false
	var lastReq triage.Request
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[]}`))
			return
		}
		if failing {
			http.Error(w, `{"detail":"boom"}`, 500)
			return
		}
		lastReq = triage.Request{}
		json.NewDecoder(r.Body).Decode(&lastReq)
		ans := map[string]any{}
		for id := range lastReq.Questions {
			ans[id] = map[string]any{"type": "noul", "noul": map[string]float64{"spec_addresses_ticket": 0.9, "acceptance_observable": 0.4, "no_scope_creep": 0.8}[id]}
		}
		json.NewEncoder(w).Encode(map[string]any{"model": triage.Model, "answers": ans})
	}))
	defer ts.Close()
	keys, _ := triage.NewSealer(bytes.Repeat([]byte{1}, 32))
	svc := &triage.Service{DB: pool, Q: store.New(pool), Keys: keys, TS: &triage.Client{BaseURL: ts.URL, HTTP: ts.Client()}}

	var alice string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	h := (&Server{Q: store.New(pool), DB: pool, Triage: svc}).Routes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	drain := func() {
		t.Helper()
		for {
			if ok, _ := svc.RunOne(ctx); !ok {
				return
			}
		}
	}
	mk := func(name string) (base string, task struct{ ID string }) {
		var p struct{ ID string }
		json.Unmarshal(do("POST", "/projects", `{"name":"`+name+`"}`).Body.Bytes(), &p)
		base = "/projects/" + p.ID
		var b struct{ Statuses []struct{ ID string } }
		json.Unmarshal(do("GET", base+"/board", "").Body.Bytes(), &b)
		if rec := do("POST", base+"/tasks", `{"title":"Slow board","description":"It takes ages","status_id":"`+b.Statuses[0].ID+`"}`); rec.Code != 201 {
			t.Fatal(rec.Body.String())
		} else {
			json.Unmarshal(rec.Body.Bytes(), &task)
		}
		return
	}
	enqueue := func(base, id string) {
		t.Helper()
		var pid, tid pgtype.UUID
		pid.Scan(strings.TrimPrefix(base, "/projects/"))
		tid.Scan(id)
		if err := svc.Q.EnqueueRefineCheck(ctx, store.EnqueueRefineCheckParams{ProjectID: pid, TaskID: tid, Spec: "Index tasks by project.", Acceptance: []string{"board loads in under 1s"}}); err != nil {
			t.Fatal(err)
		}
	}
	jobs := func(id string) (n int) {
		pool.QueryRow(ctx, "SELECT count(*) FROM refine_check_jobs WHERE task_id = $1", id).Scan(&n)
		return
	}
	check := func(base, id string) map[string]any {
		var out struct {
			RefineCheck map[string]any `json:"refine_check"`
		}
		if rec := do("GET", base+"/tasks/"+id+"/triage", ""); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		} else {
			json.Unmarshal(rec.Body.Bytes(), &out)
		}
		return out.RefineCheck
	}

	// No key: nothing queued, nothing stored.
	base, task := mk("nokey")
	enqueue(base, task.ID)
	if jobs(task.ID) != 0 || check(base, task.ID) != nil {
		t.Fatal("a project without a key got a check")
	}

	// Key: one stored run, the exact request kept, three probabilities shown.
	base, task = mk("keyed")
	if rec := do("PUT", base+"/triage-key", `{"key":"k"}`); rec.Code != 204 {
		t.Fatal(rec.Body.String())
	}
	drain() // the new task's triage job, if any
	enqueue(base, task.ID)
	drain()
	got := check(base, task.ID)
	if got == nil || got["spec_addresses_ticket"] != 0.9 || got["acceptance_observable"] != 0.4 || got["no_scope_creep"] != 0.8 {
		t.Fatalf("refine_check: %+v", got)
	}
	if jobs(task.ID) != 0 {
		t.Fatal("job not dropped after the run")
	}
	var reqStored string
	pool.QueryRow(ctx, "SELECT request::text FROM refine_check_runs WHERE task_id = $1", task.ID).Scan(&reqStored)
	if !strings.Contains(reqStored, "Index tasks by project.") || !strings.Contains(reqStored, "board loads in under 1s") {
		t.Fatalf("stored request lacks the spec: %s", reqStored)
	}

	// TypeSafe down: only a job error, the task and its refinement stay as they were.
	failing = true
	enqueue(base, task.ID)
	drain()
	var lastErr string
	pool.QueryRow(ctx, "SELECT COALESCE(last_error,'') FROM refine_check_jobs WHERE task_id = $1", task.ID).Scan(&lastErr)
	if lastErr == "" {
		t.Fatal("a failing TypeSafe left no job error")
	}
	var runs int
	pool.QueryRow(ctx, "SELECT count(*) FROM refine_check_runs WHERE task_id = $1", task.ID).Scan(&runs)
	if runs != 1 {
		t.Fatalf("%d runs, want the one from before the outage", runs)
	}
}
