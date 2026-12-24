package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// archive_task over MCP (OSF-115): POST /agent/tasks/{key}/archive with no
// body and no claim held; the factory's 429 text reaches the agent unchanged.
// No DB: a fake factory.
func TestMCPArchiveTask(t *testing.T) {
	const capped = "this token archived 60 tasks in the last hour; an agent token may archive 60 per hour; try again after 2026-12-24T12:00:00Z"
	var paths []string
	limit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || !strings.HasSuffix(r.URL.Path, "/archive") {
			http.NotFound(w, r)
			return
		}
		if b, _ := io.ReadAll(r.Body); len(b) != 0 {
			http.Error(w, "unexpected body", http.StatusBadRequest)
			return
		}
		paths = append(paths, r.URL.Path)
		if limit {
			w.Header().Set("Retry-After", "120")
			http.Error(w, capped, http.StatusTooManyRequests)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"key": "OSF-9", "title": "Old", "status_id": "S", "priority": "none", "due_at": nil, "archived_at": "2026-12-24T11:00:00Z"})
	}))
	defer srv.Close()

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go serveMCP(ctx, newClient(config{URL: srv.URL, Token: "osf_x"}), nil, nil, inR, outW)
	rd := bufio.NewScanner(outR)
	rd.Buffer(make([]byte, 1<<20), 8<<20)
	id := 0
	rpc := func(method, params string) []byte {
		t.Helper()
		id++
		fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":%q,"params":%s}`+"\n", id, method, params)
		if !rd.Scan() {
			t.Fatal("no reply")
		}
		return rd.Bytes()
	}
	call := func(args string) (string, bool) {
		t.Helper()
		var m struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		raw := rpc("tools/call", fmt.Sprintf(`{"name":"archive_task","arguments":%s}`, args))
		if err := json.Unmarshal(raw, &m); err != nil || len(m.Result.Content) == 0 {
			t.Fatalf("archive_task: %s", raw)
		}
		return m.Result.Content[0].Text, m.Result.IsError
	}

	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	json.Unmarshal(rpc("tools/list", `{}`), &list)
	if !slices.ContainsFunc(list.Result.Tools, func(x struct{ Name string }) bool { return x.Name == "archive_task" }) {
		t.Fatal("tools/list has no archive_task")
	}
	if slices.ContainsFunc(list.Result.Tools, func(x struct{ Name string }) bool { return strings.Contains(x.Name, "delete") }) {
		t.Fatal("an agent tool deletes tickets")
	}

	text, isErr := call(`{"key":" osf-9 "}`)
	if isErr || !strings.Contains(text, "Archived OSF-9") {
		t.Fatalf("archive: %q", text)
	}
	if len(paths) != 1 || paths[0] != "/agent/tasks/OSF-9/archive" {
		t.Fatalf("sent to %v", paths)
	}
	if text, isErr := call(`{}`); !isErr || !strings.Contains(text, "key is required") {
		t.Fatalf("no key: %q", text)
	}

	limit = true
	if text, isErr := call(`{"key":"OSF-9"}`); !isErr || !strings.Contains(text, capped) {
		t.Fatalf("429: %q", text)
	}
}
