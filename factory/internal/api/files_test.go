package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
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
