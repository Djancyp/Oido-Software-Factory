package triage

import (
	"bytes"
	"encoding/json"
	"testing"
)

func n(p float64) Answer { return Answer{Type: "noul", Noul: &p} }

func prio(ps ...float64) Answer {
	m := map[string]float64{}
	for i, p := range ps {
		m[string(rune('0'+i))] = p
	}
	return Answer{Type: "score", Probabilities: m}
}

func choice(name string, p float64) Answer {
	return Answer{Type: "choice", Choice: name, Probabilities: map[string]float64{name: p}}
}

func TestDecide(t *testing.T) {
	in := Input{
		Statuses: []Option{{ID: "s-todo", Name: "To do", Hint: "x"}, {ID: "s-info", Name: "Needs info", Hint: "y"}},
		Tags:     []Option{{ID: "g-bug", Name: "bug", Hint: "b"}},
		Dups:     []Candidate{{ID: "d1", Key: "OSF-1"}},
	}
	// Actionable already judged: the base cases stay about columns, tags, priority.
	fresh := Current{StatusID: "s-todo", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}, Actionable: "true"}
	unjudged := fresh
	unjudged.Actionable = ""
	base := func() map[string]Answer {
		return map[string]Answer{
			qStatus: choice("Needs info", 0.9), qStatusFit: n(0.9),
			qTag("g-bug"): n(0.95), qDup("d1"): n(0.1),
			qPriority: prio(0.05, 0.1, 0.8, 0.05), qConcrete: n(0.9), qWorkItem: n(0.95),
			qActionable: n(0.9), qDep("d1"): n(0.1),
		}
	}
	kinds := func(as []Action) (s string) {
		for _, a := range as {
			s += a.Kind + "=" + a.Value + " "
		}
		return s
	}
	cases := []struct {
		name               string
		cur                Current
		edit               func(map[string]Answer)
		dismissed          map[string]bool
		applied, suggested string
	}{
		{"all clear", fresh, nil, nil, "status=Needs info tag=bug priority=high ", ""},
		{"unsure column → suggest", fresh, func(a map[string]Answer) { a[qStatus] = choice("Needs info", 0.6) }, nil,
			"tag=bug priority=high ", "status=Needs info "},
		{"no column fits → nothing", fresh, func(a map[string]Answer) { a[qStatusFit] = n(0.2) }, nil,
			"tag=bug priority=high ", ""},
		{"fit unsettled → suggest", fresh, func(a map[string]Answer) { a[qStatusFit] = n(0.5) }, nil,
			"tag=bug priority=high ", "status=Needs info "},
		{"already in chosen column", fresh, func(a map[string]Answer) { a[qStatus] = choice("To do", 0.9) }, nil,
			"tag=bug priority=high ", ""},
		{"active task keeps its column, priority set by a person", Current{StatusID: "s-x", StatusCategory: "active", Priority: "low", TagIDs: map[string]bool{"g-bug": true}, Actionable: "true"},
			nil, nil, "", ""},
		{"tag unsure, priority two-peaked", fresh, func(a map[string]Answer) {
			a[qTag("g-bug")] = n(0.6)
			a[qPriority] = prio(0.45, 0.05, 0.05, 0.45)
		}, nil, "status=Needs info ", "tag=bug priority=low "},
		{"dismissed stays dismissed", fresh, func(a map[string]Answer) { a[qStatus] = choice("Needs info", 0.6) },
			map[string]bool{"status:s-info:Needs info": true}, "tag=bug priority=high ", ""},
		{"placeholder ticket → no priority", fresh, func(a map[string]Answer) {
			a[qConcrete] = n(0.1)
			a[qPriority] = prio(0.96, 0.04, 0, 0)
		}, nil, "status=Needs info tag=bug ", ""},
		{"maybe concrete → priority suggested", fresh, func(a map[string]Answer) { a[qConcrete] = n(0.5) }, nil,
			"status=Needs info tag=bug ", "priority=high "},
		{"not a ticket → archive only", fresh, func(a map[string]Answer) { a[qWorkItem] = n(0.05) }, nil,
			"not_ticket=not a work item ", ""},
		{"maybe not a ticket → suggest archive only", fresh, func(a map[string]Answer) { a[qWorkItem] = n(0.2) }, nil,
			"", "not_ticket=not a work item "},
		{"not a ticket but linked to an issue → suggest", Current{StatusID: "s-todo", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}, Linked: true},
			func(a map[string]Answer) { a[qWorkItem] = n(0.05) }, nil, "", "not_ticket=not a work item "},
		{"dismissed not-a-ticket → normal triage", fresh, func(a map[string]Answer) { a[qWorkItem] = n(0.2) },
			map[string]bool{"not_ticket::not a work item": true}, "status=Needs info tag=bug priority=high ", ""},
		{"sure duplicate → archive only", fresh, func(a map[string]Answer) { a[qDup("d1")] = n(0.95) }, nil,
			"duplicate=OSF-1 ", ""},
		{"sure duplicate of a linked task → flag", Current{StatusID: "s-todo", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}, Linked: true, Actionable: "true"},
			func(a map[string]Answer) { a[qDup("d1")] = n(0.95) }, nil, "status=Needs info tag=bug priority=high ", "duplicate=OSF-1 "},
		{"unjudged + clear → actionable", unjudged, nil, nil, "status=Needs info tag=bug actionable=true priority=high ", ""},
		{"unjudged + vague → not actionable", unjudged, func(a map[string]Answer) { a[qActionable] = n(0.1) }, nil,
			"status=Needs info tag=bug actionable=false priority=high ", ""},
		{"unjudged + unsure → suggest nearer side", unjudged, func(a map[string]Answer) { a[qActionable] = n(0.4) }, nil,
			"status=Needs info tag=bug priority=high ", "actionable=false "},
		{"judged by a person → untouched", Current{StatusID: "s-todo", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}, Actionable: "false"},
			nil, nil, "status=Needs info tag=bug priority=high ", ""},
		{"sure dependency → applied", fresh, func(a map[string]Answer) { a[qDep("d1")] = n(0.9) }, nil,
			"status=Needs info tag=bug dependency=OSF-1 priority=high ", ""},
		{"unsure dependency → suggest only", fresh, func(a map[string]Answer) { a[qDep("d1")] = n(0.8) }, nil,
			"status=Needs info tag=bug priority=high ", "dependency=OSF-1 "},
		{"dependency at the apply line", fresh, func(a map[string]Answer) { a[qDep("d1")] = n(DepApply) }, nil,
			"status=Needs info tag=bug dependency=OSF-1 priority=high ", ""},
		{"actionable at the yes line", unjudged, func(a map[string]Answer) { a[qActionable] = n(ActionableYes) }, nil,
			"status=Needs info tag=bug actionable=true priority=high ", ""},
		{"actionable just below the yes line → suggest", unjudged, func(a map[string]Answer) { a[qActionable] = n(ActionableYes - 0.01) }, nil,
			"status=Needs info tag=bug priority=high ", "actionable=true "},
		{"actionable at the no line", unjudged, func(a map[string]Answer) { a[qActionable] = n(ActionableNo) }, nil,
			"status=Needs info tag=bug actionable=false priority=high ", ""},
		{"actionable just above the no line → suggest", unjudged, func(a map[string]Answer) { a[qActionable] = n(ActionableNo + 0.01) }, nil,
			"status=Needs info tag=bug priority=high ", "actionable=false "},
		{"dependency already there → nothing", Current{StatusID: "s-todo", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}, Actionable: "true", BlockerIDs: map[string]bool{"d1": true}},
			func(a map[string]Answer) { a[qDep("d1")] = n(0.9) }, nil, "status=Needs info tag=bug priority=high ", ""},
		{"duplicate wins over dependency", fresh, func(a map[string]Answer) {
			a[qDup("d1")] = n(0.7)
			a[qDep("d1")] = n(0.9)
		}, nil, "status=Needs info tag=bug priority=high ", "duplicate=OSF-1 "},
		{"possible duplicate → flag", fresh, func(a map[string]Answer) { a[qDup("d1")] = n(0.7) }, nil,
			"status=Needs info tag=bug priority=high ", "duplicate=OSF-1 "},
	}
	for _, c := range cases {
		ans := base()
		if c.edit != nil {
			c.edit(ans)
		}
		applied, suggested, err := Decide(in, c.cur, ans, c.dismissed)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if kinds(applied) != c.applied || kinds(suggested) != c.suggested {
			t.Errorf("%s: applied %q suggested %q, want %q / %q", c.name, kinds(applied), kinds(suggested), c.applied, c.suggested)
		}
	}

	// A missing answer is an error, never a "no".
	ans := base()
	delete(ans, qTag("g-bug"))
	if _, _, err := Decide(in, fresh, ans, nil); err == nil {
		t.Error("missing answer: want error")
	}
}

func TestBuildRequest(t *testing.T) {
	req := BuildRequest(Input{
		Ticket:   Ticket{Key: "OSF-2", Title: "Login broken"},
		Statuses: []Option{{ID: "s", Name: "Needs info", Hint: "h"}},
		Tags:     []Option{{ID: "g", Name: "bug", Hint: "b"}},
		Dups:     []Candidate{{ID: "d", Key: "OSF-1", Title: "Can't log in"}},
	})
	for _, id := range []string{qPriority, qConcrete, qWorkItem, qActionable, qStatus, qStatusFit, qTag("g"), qDup("d"), qDep("d")} {
		if _, ok := req.Questions[id]; !ok {
			t.Errorf("missing question %s", id)
		}
	}
	if req.Model != Model {
		t.Error("model not pinned")
	}
	// No hinted statuses: no column questions.
	if _, ok := BuildRequest(Input{}).Questions[qStatus]; ok {
		t.Error("status question without hinted statuses")
	}
	if _, err := json.Marshal(req); err != nil {
		t.Fatal(err)
	}
}

func TestSealer(t *testing.T) {
	s, err := NewSealer(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed := s.Seal("ts_secret", []byte("project-a"))
	if bytes.Contains(sealed, []byte("ts_secret")) {
		t.Fatal("plaintext in sealed key")
	}
	if got, err := s.Open(sealed, []byte("project-a")); err != nil || got != "ts_secret" {
		t.Fatalf("open: %q %v", got, err)
	}
	if _, err := s.Open(sealed, []byte("project-b")); err == nil {
		t.Fatal("sealed key opened under another project")
	}
}

func TestRefineCheck(t *testing.T) {
	req := BuildRefineCheck(RefineInput{
		Ticket: Ticket{Key: "OSF-1", Title: "Slow board", Source: "created on the project board"},
		Spec:   "Index tasks by project.", Acceptance: []string{"board loads in under 1s"}, Touches: []string{"factory/db/"},
	})
	if req.Model != Model || len(req.Questions) != 4 {
		t.Fatalf("model %q, %d questions", req.Model, len(req.Questions))
	}
	for _, id := range []string{qSpecAddresses, qAcceptance, qNoScopeCreep, qSensitive} {
		if q, ok := req.Questions[id]; !ok || q.Type != "noul" {
			t.Errorf("question %q: %+v", id, q)
		}
	}
	st := req.State.(map[string]any)
	if st["spec"] != "Index tasks by project." || len(st["acceptance"].([]string)) != 1 || st["touches"].([]string)[0] != "factory/db/" {
		t.Errorf("state: %+v", st)
	}
	empty := BuildRefineCheck(RefineInput{}).State.(map[string]any)
	if empty["acceptance"] == nil || empty["touches"] == nil {
		t.Error("nil lists must marshal as [], not null")
	}

	a, b, c, d, err := refineChecks(map[string]Answer{qSpecAddresses: n(0.9), qAcceptance: n(0.4), qNoScopeCreep: n(0.7), qSensitive: n(0.1)})
	if err != nil || a != 0.9 || b != 0.4 || c != 0.7 || d != 0.1 {
		t.Errorf("got %v %v %v %v %v", a, b, c, d, err)
	}
	for _, drop := range []string{qSpecAddresses, qAcceptance, qNoScopeCreep, qSensitive} {
		ans := map[string]Answer{qSpecAddresses: n(1), qAcceptance: n(1), qNoScopeCreep: n(1), qSensitive: n(0)}
		delete(ans, drop)
		if _, _, _, _, err := refineChecks(ans); err == nil {
			t.Errorf("missing %q is not an error", drop)
		}
	}
}

func TestAutoApprove(t *testing.T) {
	ok := ApproveFacts{Enabled: true, Awaiting: true, BlastHigh: true}
	for _, c := range []struct {
		name            string
		f               ApproveFacts
		sensitive, spec float64
		want            bool
	}{
		{"clean", ok, 0.05, 0.95, true},
		{"on the sensitive line", ok, ApproveSensitiveMax, 0.95, true},
		{"just over the sensitive line", ok, ApproveSensitiveMax + 0.01, 0.95, false},
		{"sensitive", ok, 0.9, 0.95, false},
		{"uncertain", ok, 0.5, 0.95, false},
		{"on the spec line", ok, 0.05, ApproveSpecMin, true},
		{"spec doubtful", ok, 0.05, ApproveSpecMin - 0.01, false},
		{"setting off", ApproveFacts{Awaiting: true, BlastHigh: true}, 0, 1, false},
		{"protected path overlap", ApproveFacts{Enabled: true, Awaiting: true, BlastHigh: true, ProtectedOverlap: true}, 0, 1, false},
		{"held for a path, not blast radius", ApproveFacts{Enabled: true, Awaiting: true}, 0, 1, false},
		{"nothing to approve", ApproveFacts{Enabled: true, BlastHigh: true}, 0, 1, false},
	} {
		if got := AutoApprove(c.f, c.sensitive, c.spec); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
