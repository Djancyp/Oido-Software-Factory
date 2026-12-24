package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Project files against the dev Postgres and RustFS:
// DATABASE_URL=... S3_ENDPOINT=http://localhost:9000 S3_ACCESS_KEY=... S3_SECRET_KEY=... go test ./internal/api -run TestFilesFlow
func TestFilesFlow(t *testing.T) {
	dbURL, endpoint := os.Getenv("DATABASE_URL"), os.Getenv("S3_ENDPOINT")
	if dbURL == "" || endpoint == "" {
		t.Skip("DATABASE_URL or S3_ENDPOINT not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	fs, err := files.New(ctx, endpoint, os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY"), "oido-files-test")
	if err != nil {
		t.Fatal(err)
	}

	var owner, member, stranger string
	for _, u := range []*string{&owner, &member, &stranger} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool, Files: fs}).Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, code int, what string) *httptest.ResponseRecorder {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %s, want %d", what, rec.Code, rec.Body, code)
		}
		return rec
	}

	var p struct{ ID string }
	json.Unmarshal(expect(do(owner, "POST", "/projects", `{"name":"Files"}`), 201, "create project").Body.Bytes(), &p)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	if _, err := pool.Exec(ctx, "INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", p.ID, member); err != nil {
		t.Fatal(err)
	}
	base := "/projects/" + p.ID

	expect(do(member, "POST", base+"/folders", `{"path":"docs/specs"}`), 201, "member makes nested folder")
	expect(do(member, "POST", base+"/folders", `{"path":"docs/specs"}`), 409, "folder again")
	expect(do(member, "POST", base+"/folders", `{"path":"../escape"}`), 400, "bad folder path")
	expect(do(member, "PUT", base+"/files?path=docs/specs/x.html", "<script>alert(1)</script>"), 201, "upload")
	expect(do(owner, "PUT", base+"/files?path=docs/specs/x.html", "v2"), 409, "same name")
	expect(do(owner, "PUT", base+"/files?path=docs/specs/x.html&overwrite=1", "v2"), 201, "overwrite")
	expect(do(owner, "PUT", base+"/files?path=/etc/passwd", "x"), 400, "absolute path")
	expect(do(owner, "PUT", base+"/files?path=a\\b", "x"), 400, "backslash")

	big := httptest.NewRequest("PUT", base+"/files?path=big.bin", io.LimitReader(zeros{}, maxUpload+1))
	big.ContentLength = -1 // chunked: only the body cap catches it
	big.Header.Set("X-User-Id", owner)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, big)
	expect(rec, 413, "over 100 MiB, chunked")

	var top, specs struct{ Folders, Files []files.Entry }
	json.Unmarshal(expect(do(member, "GET", base+"/files", ""), 200, "list top").Body.Bytes(), &top)
	if len(top.Folders) != 1 || top.Folders[0].Path != "docs" || len(top.Files) != 0 {
		t.Fatalf("top listing: %+v", top)
	}
	json.Unmarshal(expect(do(member, "GET", base+"/files?prefix=docs/specs/", ""), 200, "list specs").Body.Bytes(), &specs)
	if len(specs.Files) != 1 || specs.Files[0].Name != "x.html" || specs.Files[0].Size != 2 {
		t.Fatalf("specs listing: %+v", specs)
	}

	dl := expect(do(member, "GET", base+"/files/content?path=docs/specs/x.html", ""), 200, "download")
	if dl.Body.String() != "v2" || dl.Header().Get("X-Content-Type-Options") != "nosniff" ||
		dl.Header().Get("Content-Security-Policy") != "sandbox" || dl.Header().Get("Content-Type") != "application/octet-stream" ||
		dl.Header().Get("Content-Disposition") != `attachment; filename=x.html` {
		t.Fatalf("download: %q %v", dl.Body, dl.Header())
	}

	for _, r := range []struct{ method, path string }{
		{"GET", "/files"}, {"GET", "/files/content?path=docs/specs/x.html"}, {"PUT", "/files?path=y"},
		{"DELETE", "/files?path=docs/specs/x.html"}, {"POST", "/folders"},
	} {
		expect(do(stranger, r.method, base+r.path, `{"path":"z"}`), 404, "stranger "+r.method+" "+r.path)
	}

	expect(do(member, "DELETE", base+"/files?path=docs", ""), 409, "non-empty folder")
	expect(do(member, "DELETE", base+"/files?path=docs/specs/x.html", ""), 204, "delete file")
	expect(do(member, "DELETE", base+"/files?path=docs/specs/x.html", ""), 404, "delete again")
	expect(do(member, "DELETE", base+"/files?path=docs/specs", ""), 204, "delete empty folder")

	var actions string
	pool.QueryRow(ctx, "SELECT string_agg(action, ',' ORDER BY id) FROM audit_events WHERE project_id = $1 AND action LIKE 'f%'", p.ID).Scan(&actions)
	if actions != "folder.create,file.upload,file.upload,file.delete,file.delete" {
		t.Fatalf("audit: %q", actions)
	}

	// Project delete takes its files along.
	expect(do(owner, "PUT", base+"/files?path=left.txt", "x"), 201, "upload before delete")
	expect(do(owner, "DELETE", base, ""), 204, "delete project")
	if ok, err := fs.FileExists(ctx, p.ID, "left.txt"); ok || err != nil {
		t.Fatalf("file survived project delete: %v %v", ok, err)
	}

	off := (&Server{Q: store.New(pool), DB: pool}).Routes()
	req := httptest.NewRequest("GET", base+"/files", nil)
	req.Header.Set("X-User-Id", owner)
	rec = httptest.NewRecorder()
	off.ServeHTTP(rec, req)
	expect(rec, 503, "storage not configured")
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

// Agents carry their claim's attachments onto the tasks they file (ADR-F4):
// follow-ups (POST /agent/tasks) and refine split parts. Only paths already
// attached to the parent; no storage involved, so Files is unset here.
// DATABASE_URL=... go test ./internal/api -run TestAgentFiledAttachments
func TestAgentFiledAttachments(t *testing.T) {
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
	var owner string
	if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", owner)
	srv := &Server{Q: store.New(pool), DB: pool} // no file storage
	h, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", owner)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	var token string
	ag := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, code int, what string, want ...string) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %s, want %d", what, rec.Code, rec.Body, code)
		}
		for _, w := range want {
			if !strings.Contains(rec.Body.String(), w) {
				t.Fatalf("%s: body %q lacks %q", what, rec.Body, w)
			}
		}
	}
	decodeInto := func(rec *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var p struct{ ID string }
	r := do("POST", "/projects", `{"name":"Carry"}`)
	expect(r, 201, "project")
	decodeInto(r, &p)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	base := "/projects/" + p.ID
	var key string
	pool.QueryRow(ctx, "SELECT key FROM projects WHERE id = $1", p.ID).Scan(&key)

	var refineCol struct{ ID string } // seeded Refine, agent_role refine
	if err := pool.QueryRow(ctx, "SELECT id FROM board_statuses WHERE project_id = $1 AND agent_role = 'refine'", p.ID).Scan(&refineCol.ID); err != nil {
		t.Fatal(err)
	}
	var parent, other struct {
		ID     string
		Number int
	}
	r = do("POST", base+"/tasks", `{"title":"parent","status_id":"`+refineCol.ID+`","priority":"normal"}`)
	expect(r, 201, "parent")
	decodeInto(r, &parent)
	r = do("POST", base+"/tasks", `{"title":"other","status_id":"`+refineCol.ID+`"}`)
	expect(r, 201, "other")
	decodeInto(r, &other)
	for _, a := range [][2]string{{parent.ID, "specs/a.md"}, {parent.ID, "shots/b.png"}, {other.ID, "other.md"}} {
		if _, err := pool.Exec(ctx, "INSERT INTO task_attachments (project_id, task_id, path) VALUES ($1, $2, $3)", p.ID, a[0], a[1]); err != nil {
			t.Fatal(err)
		}
	}
	var tok struct{ Token string }
	r = do("POST", base+"/agent-tokens", `{"name":"a1"}`)
	expect(r, 201, "token")
	decodeInto(r, &tok)
	token = tok.Token
	expect(ag("/agent/claim?role=refine", ""), 200, "claim", parent.ID)

	attached := func(number int) string {
		t.Helper()
		var s string
		pool.QueryRow(ctx, `SELECT coalesce(string_agg(a.path, ',' ORDER BY a.path), '') FROM task_attachments a
			JOIN tasks t ON t.id = a.task_id WHERE t.project_id = $1 AND t.number = $2`, p.ID, number).Scan(&s)
		return s
	}
	state := func() string {
		var n, next int
		pool.QueryRow(ctx, "SELECT count(*) FROM tasks WHERE project_id = $1", p.ID).Scan(&n)
		pool.QueryRow(ctx, "SELECT next_task_number FROM projects WHERE id = $1", p.ID).Scan(&next)
		return fmt.Sprint(n, next)
	}
	before := state()

	// follow-ups: rejected ones file nothing and consume no number
	from := `"from":"` + parent.ID + `"`
	expect(ag("/agent/tasks", `{"title":"f","attachments":["specs/a.md"]}`), 400, "no from", "attachments need from")
	expect(ag("/agent/tasks", `{"title":"f",`+from+`,"attachments":["other.md"]}`), 400, "foreign path",
		fmt.Sprintf(`attachment "other.md" is not attached to %s-%d`, key, parent.Number))
	for _, bad := range []string{`""`, `"../x"`, `"a\\b"`, `"a/"`, `"/a"`, `"` + strings.Repeat("x", 513) + `"`} {
		expect(ag("/agent/tasks", `{"title":"f",`+from+`,"attachments":[`+bad+`]}`), 400, "bad path "+bad[:min(len(bad), 10)], "not a clean file path")
	}
	expect(ag("/agent/tasks", `{"title":"f",`+from+`,"attachments":[`+strings.Repeat(`"specs/a.md",`, 20)+`"specs/a.md"]}`), 400, "too many", "at most 20 attachments")
	if got := state(); got != before {
		t.Fatalf("a rejected filing left tasks behind: %s, was %s", got, before)
	}
	var filed struct{ Key string }
	r = ag("/agent/tasks", `{"title":"f",`+from+`,"attachments":["specs/a.md","shots/b.png","specs/a.md"]}`)
	expect(r, 201, "file with attachments")
	decodeInto(r, &filed)
	n, _ := strconv.Atoi(strings.TrimPrefix(filed.Key, key+"-"))
	if got := attached(n); got != "shots/b.png,specs/a.md" {
		t.Fatalf("filed task attachments: %q", got)
	}
	var detail string
	pool.QueryRow(ctx, "SELECT detail->>'attachments' FROM audit_events WHERE project_id = $1 AND action = 'agent.file' ORDER BY id DESC LIMIT 1", p.ID).Scan(&detail)
	if detail != `["specs/a.md", "shots/b.png"]` {
		t.Fatalf("agent.file detail attachments: %s", detail)
	}

	// refine split parts: a bad path rejects the whole hand-back, the claim stays
	before = state()
	complete := "/agent/claims/" + parent.ID + "/complete"
	expect(ag(complete, `{"summary":"spec","blast_radius":"low","split":[{"title":"p1","attachments":["specs/a.md"]},{"title":"p2","attachments":["other.md"]}]}`),
		400, "split foreign path", `attachment "other.md" is not attached`)
	expect(ag(complete, `{"summary":"spec","blast_radius":"low","split":[{"title":"p1","attachments":["../a"]}]}`), 400, "split bad path", "split: ")
	if got := state(); got != before {
		t.Fatalf("a rejected refine filed parts: %s, was %s", got, before)
	}
	expect(ag(complete, `{"summary":"spec","blast_radius":"low","split":[{"title":"p1","attachments":["specs/a.md"]},{"title":"p2"}]}`), 204, "split")
	var p1, p2 int
	pool.QueryRow(ctx, "SELECT number FROM tasks WHERE project_id = $1 AND title = 'p1'", p.ID).Scan(&p1)
	pool.QueryRow(ctx, "SELECT number FROM tasks WHERE project_id = $1 AND title = 'p2'", p.ID).Scan(&p2)
	if a1, a2 := attached(p1), attached(p2); p1 == 0 || a1 != "specs/a.md" || a2 != "" {
		t.Fatalf("split attachments: %d %q, %d %q", p1, a1, p2, a2)
	}
}

// Phase 2: move, recursive delete, previews, attachments, agent download.
// Same env as TestFilesFlow.
func TestFilesPhase2(t *testing.T) {
	dbURL, endpoint := os.Getenv("DATABASE_URL"), os.Getenv("S3_ENDPOINT")
	if dbURL == "" || endpoint == "" {
		t.Skip("DATABASE_URL or S3_ENDPOINT not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	fs, err := files.New(ctx, endpoint, os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY"), "oido-files-test")
	if err != nil {
		t.Fatal(err)
	}
	var owner, stranger string
	for _, u := range []*string{&owner, &stranger} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	srv := &Server{Q: store.New(pool), DB: pool, Files: fs}
	h, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(user, method, path, body string, hdr ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	ag := func(token, path string, body ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, strings.NewReader(strings.Join(body, "")))
		if !strings.Contains(path, "/content") {
			req.Method = "POST"
		}
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) *httptest.ResponseRecorder {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %s, want %d", what, rec.Code, rec.Body, code)
		}
		if len(out) > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
		return rec
	}
	type taskAtts struct {
		Attachments []struct {
			Path    string
			Size    int64
			Missing bool
		}
	}
	var p struct{ ID string }
	expect(do(owner, "POST", "/projects", `{"name":"Files2"}`), 201, "project", &p)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	base := "/projects/" + p.ID
	attPaths := func(what string) string {
		t.Helper()
		var tk taskAtts
		expect(do(owner, "GET", base+"/tasks/1", ""), 200, what, &tk)
		var ps []string
		for _, a := range tk.Attachments {
			ps = append(ps, fmt.Sprintf("%s:%d:%v", a.Path, a.Size, a.Missing))
		}
		return strings.Join(ps, ",")
	}

	var ready struct{ ID string }
	expect(do(owner, "POST", base+"/statuses", `{"name":"Ready","category":"todo"}`), 201, "ready col", &ready)
	expect(do(owner, "PATCH", base+"/statuses/"+ready.ID, `{"agent_role":"code"}`), 200, "flag ready")
	var tk struct{ ID string }
	expect(do(owner, "POST", base+"/tasks", `{"title":"t","status_id":"`+ready.ID+`","priority":"normal"}`), 201, "task", &tk)
	expect(do(owner, "PATCH", base+"/tasks/"+tk.ID, `{"actionable":true}`), 200, "actionable")
	att := base + "/tasks/" + tk.ID + "/attachments"

	expect(do(owner, "PUT", base+"/files?path=docs/a.txt", "hello"), 201, "upload a")
	expect(do(owner, "PUT", base+"/files?path=docs/sub/b%25_.png", "png!"), 201, "upload b") // % and _ in a name
	expect(do(owner, "PUT", base+"/files?path=img.svg", "<svg/>"), 201, "upload svg")

	// previews: allow-listed by extension; everything else stays a download
	pv := expect(do(owner, "GET", base+"/files/content?path=docs/a.txt&inline=1", ""), 200, "inline text")
	if pv.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.HasPrefix(pv.Header().Get("Content-Disposition"), "inline") ||
		pv.Header().Get("Content-Security-Policy") != "sandbox" || pv.Body.String() != "hello" {
		t.Fatalf("inline text: %v %q", pv.Header(), pv.Body)
	}
	sv := expect(do(owner, "GET", base+"/files/content?path=img.svg&inline=1", ""), 200, "inline svg")
	if sv.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(sv.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("svg must not render: %v", sv.Header())
	}
	rg := expect(do(owner, "GET", base+"/files/content?path=docs/a.txt", "", "Range", "bytes=1-2"), 206, "range")
	if rg.Body.String() != "el" {
		t.Fatalf("range body %q", rg.Body)
	}

	// attachments
	expect(do(owner, "POST", att, `{"path":"docs/a.txt"}`), 201, "attach a")
	expect(do(owner, "POST", att, `{"path":"docs/a.txt"}`), 409, "attach a again")
	expect(do(owner, "POST", att, `{"path":"docs/sub/b%_.png"}`), 201, "attach b")
	expect(do(owner, "POST", att, `{"path":"nope.txt"}`), 404, "attach missing file")
	expect(do(stranger, "POST", att, `{"path":"docs/a.txt"}`), 404, "stranger attaches")
	expect(do(stranger, "DELETE", att+"?path=docs/a.txt", ""), 404, "stranger detaches")
	if got := attPaths("task"); got != "docs/a.txt:5:false,docs/sub/b%_.png:4:false" {
		t.Fatalf("attachments: %s", got)
	}

	var st struct {
		Files, Attached int
	}
	expect(do(owner, "GET", base+"/files/stat?path=docs", ""), 200, "stat", &st)
	if st.Files != 2 || st.Attached != 2 {
		t.Fatalf("stat: %+v", st)
	}

	// move: a folder, then a file; attachments follow
	expect(do(owner, "POST", base+"/files/move", `{"from":"docs","to":"docs/inner"}`), 400, "into itself")
	expect(do(owner, "POST", base+"/files/move", `{"from":"docs","to":"img.svg"}`), 409, "onto a file")
	expect(do(owner, "POST", base+"/files/move", `{"from":"ghost","to":"x"}`), 404, "missing source")
	expect(do(owner, "POST", base+"/files/move", `{"from":"docs","to":"../x"}`), 400, "bad target")
	expect(do(stranger, "POST", base+"/files/move", `{"from":"docs","to":"x"}`), 404, "stranger moves")
	expect(do(owner, "POST", base+"/files/move", `{"from":"docs","to":"archive"}`), 200, "move folder")
	expect(do(owner, "POST", base+"/files/move", `{"from":"archive/a.txt","to":"archive/renamed.txt"}`), 200, "rename file")
	if got := attPaths("after move"); got != "archive/renamed.txt:5:false,archive/sub/b%_.png:4:false" {
		t.Fatalf("attachments after move: %s", got)
	}
	var top struct{ Folders, Files []files.Entry }
	expect(do(owner, "GET", base+"/files", ""), 200, "list", &top)
	if len(top.Folders) != 1 || top.Folders[0].Path != "archive" || len(top.Files) != 1 {
		t.Fatalf("after move: %+v", top)
	}

	// agent: claim lists attachments; download only those, only while claimed
	var tok, tok2 struct{ Token string }
	expect(do(owner, "POST", base+"/agent-tokens", `{"name":"a1"}`), 201, "token", &tok)
	expect(do(owner, "POST", base+"/agent-tokens", `{"name":"a2"}`), 201, "token 2", &tok2)
	// b goes missing behind the API's back: the claim still lists it, flagged
	if _, err := fs.Delete(ctx, p.ID, "archive/sub/b%_.png"); err != nil {
		t.Fatal(err)
	}
	var claim struct {
		Attachments []struct {
			Path    string
			Size    int64
			Missing bool
		}
	}
	expect(ag(tok.Token, "/agent/claim"), 200, "claim", &claim)
	var cps []string
	for _, a := range claim.Attachments {
		cps = append(cps, fmt.Sprintf("%s:%d:%v", a.Path, a.Size, a.Missing))
	}
	if got := strings.Join(cps, ","); got != "archive/renamed.txt:5:false,archive/sub/b%_.png:0:true" {
		t.Fatalf("claim attachments: %s", got)
	}
	ac := "/agent/claims/" + tk.ID + "/attachments/content?path="
	if b := expect(ag(tok.Token, ac+"archive/renamed.txt"), 200, "agent download").Body.String(); b != "hello" {
		t.Fatalf("agent download %q", b)
	}
	if b := expect(ag(tok.Token, ac+"archive/sub/b%25_.png"), 404, "agent: missing file").Body.String(); !strings.Contains(b, "removed from project storage") {
		t.Fatalf("missing file body %q", b)
	}
	expect(do(owner, "PUT", base+"/files?path=archive/sub/b%25_.png", "png!"), 201, "re-upload b")
	expect(ag(tok.Token, ac+"img.svg"), 404, "agent: not attached")
	expect(ag(tok2.Token, ac+"archive/renamed.txt"), 404, "agent: no claim")
	expect(ag(tok.Token, "/agent/claims/"+tk.ID+"/release", `{"reason":"failed","note":"test"}`), 204, "release")
	expect(ag(tok.Token, ac+"archive/renamed.txt"), 404, "agent: released")

	// recursive delete takes the attachments along; detach
	expect(do(owner, "DELETE", base+"/files?path=archive", ""), 409, "not recursive")
	expect(do(owner, "DELETE", base+"/files?path=archive&recursive=1", ""), 204, "recursive")
	expect(do(owner, "DELETE", base+"/files?path=archive&recursive=1", ""), 404, "recursive again")
	if got := attPaths("after delete"); got != "" {
		t.Fatalf("attachments after delete: %s", got)
	}
	expect(do(owner, "POST", att, `{"path":"img.svg"}`), 201, "attach svg")
	expect(do(owner, "DELETE", att+"?path=img.svg", ""), 204, "detach")
	expect(do(owner, "DELETE", att+"?path=img.svg", ""), 404, "detach again")
	if ok, _ := fs.FileExists(ctx, p.ID, "img.svg"); !ok {
		t.Fatal("detach removed the file")
	}

	var actions string
	pool.QueryRow(ctx, "SELECT string_agg(action, ',' ORDER BY id) FROM audit_events WHERE project_id = $1 AND action ~ '^(file|folder|task\\.(at|de)tach)'", p.ID).Scan(&actions)
	if actions != "file.upload,file.upload,file.upload,task.attach,task.attach,file.move,file.move,folder.delete,task.attach,task.detach" {
		t.Fatalf("audit: %q", actions)
	}
}
