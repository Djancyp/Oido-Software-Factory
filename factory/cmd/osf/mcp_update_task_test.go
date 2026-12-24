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

// update_task over MCP (OSF-114): PATCH /agent/tasks/{key} with only the
// allowed fields, no claim held; a 403 reads as "cannot change tasks". No DB:
// a fake factory.
func TestMCPUpdateTask(t *testing.T) {
	var got []map[string]any
	var paths []string
	deny := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PATCH" || !strings.HasPrefix(r.URL.Path, "/agent/tasks/") {
			http.NotFound(w, r)
			return
		}
		if deny {
			http.Error(w, "this token cannot change tasks", http.StatusForbidden)
			return
		}
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		got, paths = append(got, b), append(paths, r.URL.Path)
		json.NewEncoder(w).Encode(map[string]any{"key": "OSF-9", "title": "New", "status_id": "S", "priority": "high", "due_at": nil})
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
		raw := rpc("tools/call", fmt.Sprintf(`{"name":"update_task","arguments":%s}`, args))
		if err := json.Unmarshal(raw, &m); err != nil || len(m.Result.Content) == 0 {
			t.Fatalf("update_task: %s", raw)
		}
		return m.Result.Content[0].Text, m.Result.IsError
	}

	var list struct {
		Result struct{ Tools []struct{ Name string } }
	}
	json.Unmarshal(rpc("tools/list", `{}`), &list)
	if !slices.ContainsFunc(list.Result.Tools, func(x struct{ Name string }) bool { return x.Name == "update_task" }) {
		t.Fatal("tools/list has no update_task")
	}

	// no claim held; key normalised; only allowed fields go through
	text, isErr := call(`{"key":" osf-9 ","title":"New","priority":"high","due_at":null,"status_id":"S2","actionable":true}`)
	if isErr || !strings.Contains(text, "Updated OSF-9") {
		t.Fatalf("update: %q", text)
	}
	if len(got) != 1 || paths[0] != "/agent/tasks/OSF-9" {
		t.Fatalf("sent %v to %v", got, paths)
	}
	if b := got[0]; b["title"] != "New" || b["priority"] != "high" || b["due_at"] != nil || len(b) != 3 {
		t.Fatalf("body: %v", b)
	}

	if text, isErr := call(`{"title":"x"}`); !isErr || !strings.Contains(text, "key is required") {
		t.Fatalf("no key: %q", text)
	}
	if text, isErr := call(`{"key":"OSF-9"}`); !isErr || !strings.Contains(text, "nothing to change") {
		t.Fatalf("no fields: %q", text)
	}

	deny = true
	if text, isErr := call(`{"key":"OSF-9","title":"x"}`); !isErr || !strings.Contains(text, "cannot change tasks") || !strings.Contains(text, "tasks_write") {
		t.Fatalf("403: %q", text)
	}
}
