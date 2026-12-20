package ghsync

import (
	"slices"
	"testing"
)

func TestBlockedBy(t *testing.T) {
	for _, c := range []struct {
		body string
		want []int
	}{
		{"Blocked by #12", []int{12}},
		{"depends on: #3, #4 and #4", []int{3, 4}},
		{"Blocked by o/r#7 and other/repo#8", []int{7}},
		{"BLOCKED BY #2\n\nalso depends on #1", []int{1, 2}},
		{"Fixes #5, see #6", nil},
		{"blocked by nothing yet", nil},
		{"", nil},
	} {
		if got := BlockedBy(c.body, "O/R"); !slices.Equal(got, c.want) {
			t.Errorf("%q: got %v, want %v", c.body, got, c.want)
		}
	}
}

func TestTaskRefs(t *testing.T) {
	got := TaskRefs("OSF-42: fix login (also OSF-7)", "osf-42-fix-login", "")
	want := []TaskRef{{"OSF", 42}, {"OSF", 7}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := TaskRefs("Bump to v1.2", "main"); len(got) != 0 {
		t.Fatalf("stray refs: %v", got)
	}
}
