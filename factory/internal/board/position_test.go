package board

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
)

func TestKeyBetweenSeeds(t *testing.T) {
	// migration/CreateProject seed keys must be valid and ordered
	seeds := []string{"a1", "a2", "a3", "a4"}
	for i, s := range seeds {
		if !valid(s) || (i > 0 && seeds[i-1] >= s) {
			t.Fatalf("bad seed %q", s)
		}
	}
}

func TestKeyBetweenErrors(t *testing.T) {
	for _, c := range [][2]string{{"b", "a"}, {"a", "a"}, {"a0", ""}, {"", "a-"}, {"é", ""}} {
		if _, err := KeyBetween(c[0], c[1]); err == nil {
			t.Errorf("KeyBetween(%q,%q): want error", c[0], c[1])
		}
	}
}

// Random inserts into one list (front, back, middle, same spot repeatedly):
// every key stays valid, unique, strictly between its neighbours.
func TestKeyBetweenRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	keys := []string{}
	for i := 0; i < 5000; i++ {
		var pos int
		switch r.IntN(4) {
		case 0:
			pos = 0
		case 1:
			pos = len(keys)
		case 2:
			pos = min(1, len(keys)) // hammer one spot
		default:
			pos = r.IntN(len(keys) + 1)
		}
		a, b := "", ""
		if pos > 0 {
			a = keys[pos-1]
		}
		if pos < len(keys) {
			b = keys[pos]
		}
		k, err := KeyBetween(a, b)
		if err != nil {
			t.Fatalf("KeyBetween(%q,%q): %v", a, b, err)
		}
		if !valid(k) || (a != "" && k <= a) || (b != "" && k >= b) {
			t.Fatalf("KeyBetween(%q,%q) = %q", a, b, k)
		}
		keys = slices.Insert(keys, pos, k)
	}
	if !slices.IsSorted(keys) {
		t.Fatal("not sorted")
	}
}

func TestKeyBetweenAppendStaysShort(t *testing.T) {
	k := "a4"
	for i := 0; i < 1000; i++ {
		k, _ = KeyBetween(k, "")
	}
	if len(k) > 20 {
		t.Fatalf("1000 appends → len %d", len(k))
	}
	k = "a1"
	for i := 0; i < 1000; i++ {
		k, _ = KeyBetween("", k)
	}
	if len(k) > 20 {
		t.Fatalf("1000 prepends → len %d", len(k))
	}
}

// rewrite_task_positions (migration 000033) writes 'a' || lpad(n, 10, '0') || 'V':
// valid, unique, byte-ordered like n, and KeyBetween works on and around them.
func TestRewrittenKeys(t *testing.T) {
	key := func(n int) string { return fmt.Sprintf("a%010dV", n) }
	prev := ""
	for _, n := range []int{1, 2, 9, 10, 11, 99, 100, 12345, 9999999999} {
		k := key(n)
		if !ValidKey(k) || k <= prev {
			t.Fatalf("rewritten key %q invalid or out of order after %q", k, prev)
		}
		prev = k
	}
	for _, c := range [][2]string{{"", key(1)}, {key(1), key(2)}, {key(9), key(10)}, {key(3), ""}} {
		k, err := KeyBetween(c[0], c[1])
		if err != nil || !ValidKey(k) || (c[0] != "" && k <= c[0]) || (c[1] != "" && k >= c[1]) {
			t.Fatalf("KeyBetween(%q,%q) = %q, %v", c[0], c[1], k, err)
		}
	}
	if top, _ := KeyBetween("", key(1)); len(top) > 2 {
		t.Fatalf("prepend before a rewritten column: %q, want a short key", top)
	}
}

// Prepending (new tasks go on top) grows keys by one char per ~61 inserts,
// so a busy column reaches RebalanceLen; the API then rewrites the column.
func TestPrependReachesRebalance(t *testing.T) {
	k, n := "a0000000001V", 0
	for len(k) <= RebalanceLen {
		next, err := KeyBetween("", k)
		if err != nil || !ValidKey(next) || next >= k {
			t.Fatalf("prepend before %q = %q, %v", k, next, err)
		}
		k, n = next, n+1
	}
	if n < 1000 {
		t.Fatalf("rebalance after only %d prepends", n)
	}
}

func TestValidKey(t *testing.T) {
	for k, want := range map[string]bool{"": false, "a": true, "a0": false, "a0V": true, "~a1": false, "a-1": false} {
		if ValidKey(k) != want {
			t.Errorf("ValidKey(%q) = %v, want %v", k, !want, want)
		}
	}
}

func TestProjectKey(t *testing.T) {
	for name, want := range map[string]string{
		"Oido Software Factory":   "OSF",
		"storefront":              "STO",
		"my-cool_app":             "MCA",
		"42 things":               "PRJ",
		"x":                       "PRJ",
		"Café":                    "CAF",
		"日本":                      "PRJ",
		"a b c d e f g h i j k l": "ABCDEFGHIJ",
		"2fast":                   "FA",
		"v2 api":                  "VA",
	} {
		if got := ProjectKey(name); got != want {
			t.Errorf("ProjectKey(%q) = %q, want %q", name, got, want)
		}
	}
}
