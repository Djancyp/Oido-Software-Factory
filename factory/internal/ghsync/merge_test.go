package ghsync

import (
	"reflect"
	"testing"
)

func f(title, body string, closed bool, labels ...string) Fields {
	return Fields{Title: title, Body: body, Closed: closed, Labels: labels}
}

func TestMerge(t *testing.T) {
	snap := f("T", "B", false, "bug", "ui")
	cases := []struct {
		name          string
		local, remote Fields
		merged        Fields
		local2, rem2  string // which fields change on each side: "" = none
	}{
		{"echo of our push / nothing changed", snap, snap, snap, "", ""},
		{"local title edit → push", f("T2", "B", false, "bug", "ui"), snap, f("T2", "B", false, "bug", "ui"), "", "title"},
		{"remote title edit → pull", snap, f("T3", "B", false, "bug", "ui"), f("T3", "B", false, "bug", "ui"), "title", ""},
		{"both edit title: GitHub wins", f("T2", "B", false, "bug", "ui"), f("T3", "B", false, "bug", "ui"), f("T3", "B", false, "bug", "ui"), "title", ""},
		{"different fields merge", f("T2", "B", false, "bug", "ui"), f("T", "B2", false, "bug", "ui"), f("T2", "B2", false, "bug", "ui"), "body", "title"},
		{"task moved to done → close", f("T", "B", true, "bug", "ui"), snap, f("T", "B", true, "bug", "ui"), "", "closed"},
		{"task closed while issue body edited", f("T", "B", true, "bug", "ui"), f("T", "B2", false, "bug", "ui"), f("T", "B2", true, "bug", "ui"), "body", "closed"},
		{"labels: local add + remote add", f("T", "B", false, "bug", "ui", "p1"), f("T", "B", false, "bug", "ui", "gh"), f("T", "B", false, "bug", "gh", "p1", "ui"), "labels", "labels"},
		{"labels: local remove + remote remove other", f("T", "B", false, "ui"), f("T", "B", false, "bug"), f("T", "B", false), "labels", "labels"},
		{"labels: removed remotely, kept locally", snap, f("T", "B", false, "ui"), f("T", "B", false, "ui"), "labels", ""},
		{"labels: both add same", f("T", "B", false, "bug", "ui", "x"), f("T", "B", false, "x", "bug", "ui"), f("T", "B", false, "bug", "ui", "x"), "", ""},
	}
	// reopened on GitHub (snap closed) while the task's body changed locally
	closedSnap := f("T", "B", true)
	if r := Merge(closedSnap, f("T", "B2", true), f("T", "B", false)); r.Merged.Closed || r.Merged.Body != "B2" ||
		names(r.Local) != "closed" || names(r.Remote) != "body" {
		t.Fatalf("reopen + local body: %+v local=%q remote=%q", r.Merged, names(r.Local), names(r.Remote))
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Merge(snap, c.local, c.remote)
			if !reflect.DeepEqual(r.Merged, c.merged.Normalize()) {
				t.Fatalf("merged = %+v, want %+v", r.Merged, c.merged.Normalize())
			}
			if got := names(r.Local); got != c.local2 {
				t.Errorf("local changes = %q, want %q", got, c.local2)
			}
			if got := names(r.Remote); got != c.rem2 {
				t.Errorf("remote changes = %q, want %q", got, c.rem2)
			}
			// applying the changes reaches Merged on both sides, and then
			// a second merge (the echo) is a no-op
			again := Merge(r.Merged, r.Merged, r.Merged)
			if !again.Local.Empty() || !again.Remote.Empty() {
				t.Fatal("echo after merge is not a no-op")
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	got := Fields{Labels: []string{"b", "a", "b"}}.Normalize().Labels
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
	if l := (Fields{}).Normalize().Labels; l == nil || len(l) != 0 {
		t.Fatal("nil labels should normalise to empty set")
	}
}

func names(c Changes) string {
	s := ""
	add := func(ok bool, n string) {
		if ok {
			if s != "" {
				s += ","
			}
			s += n
		}
	}
	add(c.Title != nil, "title")
	add(c.Body != nil, "body")
	add(c.Closed != nil, "closed")
	add(c.Labels != nil, "labels")
	return s
}
