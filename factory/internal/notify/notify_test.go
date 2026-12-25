package notify

import (
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestDedupe(t *testing.T) {
	var a, b pgtype.UUID
	if err := a.Scan("00000000-0000-0000-0000-000000000001"); err != nil {
		t.Fatal(err)
	}
	if err := b.Scan("00000000-0000-0000-0000-000000000002"); err != nil {
		t.Fatal(err)
	}

	got := Dedupe([]pgtype.UUID{a, b, a, {}})
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("Dedupe = %+v", got)
	}
}

func TestEnrich(t *testing.T) {
	decode := func(raw json.RawMessage) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("payload %s: %v", raw, err)
		}
		return m
	}

	task := Subject{TaskTitle: "Fix login", TaskKey: "OSF-12", ProjectName: "Factory"}
	raw, err := Enrich(nil, "task.approve", task)
	if err != nil {
		t.Fatal(err)
	}
	if m := decode(raw); m["title"] != "Fix login" || m["key"] != "OSF-12" || m["project"] != nil {
		t.Errorf("task.approve payload = %s", raw)
	}

	raw, err = Enrich(map[string]any{"role": "dev", "note": "stuck"}, "agent.release", task)
	if err != nil {
		t.Fatal(err)
	}
	if m := decode(raw); m["role"] != "dev" || m["note"] != "stuck" || m["key"] != "OSF-12" {
		t.Errorf("agent.release payload = %s", raw)
	}

	raw, err = Enrich(map[string]any{"user_id": "u", "login": "x"}, "member.add", Subject{ProjectName: "Factory"})
	if err != nil {
		t.Fatal(err)
	}
	if m := decode(raw); m["project"] != "Factory" || m["key"] != nil || m["login"] != "x" {
		t.Errorf("member.add payload = %s", raw)
	}

	raw, err = Enrich([]int{1}, "task.approve", task)
	if err != nil {
		t.Fatal(err)
	}
	if m := decode(raw); m["key"] != "OSF-12" || m["detail"] == nil {
		t.Errorf("non-object payload = %s", raw)
	}
}

func TestRules(t *testing.T) {
	want := []string{"member.add", "task.assign", "task.approve", "agent.release", "pr.feedback", "task.flag"}
	for _, action := range want {
		if _, ok := Rules[action]; !ok {
			t.Errorf("missing rule for %q", action)
		}
	}
	for _, action := range []string{"task.unassign", "task.watch", "task.move", "task.unflag", "agent.claim", "agent.complete"} {
		if _, ok := Rules[action]; ok {
			t.Errorf("unexpected rule for %q", action)
		}
	}
}
