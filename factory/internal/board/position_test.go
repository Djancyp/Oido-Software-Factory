package board

import (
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
