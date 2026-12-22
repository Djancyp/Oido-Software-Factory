package notify

import (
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

func TestRules(t *testing.T) {
	want := []string{"member.add", "task.assign", "task.approve", "agent.release", "pr.feedback"}
	for _, action := range want {
		if _, ok := Rules[action]; !ok {
			t.Errorf("missing rule for %q", action)
		}
	}
	for _, action := range []string{"task.unassign", "task.watch", "task.move", "agent.claim", "agent.complete"} {
		if _, ok := Rules[action]; ok {
			t.Errorf("unexpected rule for %q", action)
		}
	}
}
