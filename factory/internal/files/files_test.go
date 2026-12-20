package files

import (
	"strings"
	"testing"
)

func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{
		"a":             "a",
		"a/b/c.txt":     "a/b/c.txt",
		"docs/":         "docs",
		"spaces ok.pdf": "spaces ok.pdf",
		"ünï/çødé":      "ünï/çødé",
		"..a/b..":       "..a/b..",
	} {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "/", "/a", "a//b", "a/./b", ".", "..", "a/..", "../x", "a\\b",
		"a\x00b", "a\nb", "a\x7fb", "\xff", strings.Repeat("a", 256),
		strings.Repeat("a/", 257) + "a",
	} {
		if got, err := CleanPath(in); err == nil {
			t.Errorf("CleanPath(%q) = %q, want error", in, got)
		}
	}
}
