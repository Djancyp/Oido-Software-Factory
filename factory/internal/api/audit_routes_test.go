package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// Every route that changes data must write the audit trail
// (docs/architecture/audit.md, ADR-A01). Static: finds each POST/PUT/PATCH/
// DELETE handler and looks for a recording call in it or in the package
// functions it calls. A new write route fails here until it records, or is
// listed below with the reason it doesn't.
var unaudited = map[string]string{
	// a denied login has no project yet (audit rows are per project), and
	// nothing was created; approving records token.approve_login + token.create
	"POST /agent-logins/{code}/deny": "no project to record against; changes nothing but the pending login",
	"POST /notifications/{id}/read":  "personal notification read state; it is not a project action",
	"POST /notifications/read-all":   "personal notification read state; it is not a project action",
	// like a heartbeat's worktree field: a report of the developer's machine,
	// re-sent at every osf run start; it changes no task (agent-runner.md)
	"POST /agent/worktrees":         "osf run's report of a kept worktree; a view of the developer's machine, not a project action",
	"DELETE /agent/worktrees/{key}": "osf run's report that a kept worktree is gone; a view of the developer's machine, not a project action",
}

var recorders = map[string]bool{"record": true, "recordedRows": true, "enqueueRecorded": true, "event": true, "Record": true} // Record: audit.Record, called directly (mintToken)

func TestEveryWriteIsAudited(t *testing.T) {
	fset := token.NewFileSet()
	files, _ := filepath.Glob("*.go")
	funcs := map[string]*ast.FuncDecl{}
	var parsed []*ast.File
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, file)
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				funcs[fn.Name.Name] = fn
			}
		}
	}
	var records func(name string, seen map[string]bool) bool
	records = func(name string, seen map[string]bool) bool {
		fn := funcs[name]
		if fn == nil || seen[name] {
			return false
		}
		seen[name] = true
		found := false
		ast.Inspect(fn, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || found {
				return !found
			}
			var callee string
			switch f := call.Fun.(type) {
			case *ast.Ident:
				callee = f.Name
			case *ast.SelectorExpr:
				callee = f.Sel.Name
				// the triage service and syncer record inside (editRun, CreateIssue)
				if x, ok := f.X.(*ast.SelectorExpr); ok && (x.Sel.Name == "Triage" || x.Sel.Name == "Sync") && callee != "Kick" {
					found = true
					return false
				}
			}
			if recorders[callee] || records(callee, seen) {
				found = true
			}
			return !found
		})
		return found
	}
	checked := 0
	for _, file := range parsed {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Handle" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok {
				return true
			}
			route := strings.Trim(lit.Value, `"`)
			if method, _, _ := strings.Cut(route, " "); method == "GET" {
				return true
			}
			var handler string
			ast.Inspect(call.Args[1], func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == "s" {
						handler = sel.Sel.Name
					}
				}
				return true
			})
			checked++
			if _, ok := unaudited[route]; ok {
				return true
			}
			if !records(handler, map[string]bool{}) {
				t.Errorf("%s (%s) changes data but writes no audit record", route, handler)
			}
			return true
		})
	}
	if checked < 40 {
		t.Fatalf("found only %d write routes; the scan is broken", checked)
	}
}
