package api

import (
	"strings"
	"testing"
)

func TestValidBranchName(t *testing.T) {
	for _, ok := range []string{"main", "release/1.2", "feat/x-y_z", "v1.0", "a.b/c", "x@y", strings.Repeat("x", 255)} {
		if !validBranchName(ok) {
			t.Errorf("%q rejected", ok)
		}
	}
	for _, bad := range []string{
		"", "has space", "a..b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", `a\b`,
		"-x", "/x", "x/", "x.lock", "a/b.lock/c", ".x", "a/.b", "x.", "a@{b", "@", "a//b",
		"a\x01b", "a\x7fb", "a\tb", "\xff", strings.Repeat("x", 256),
	} {
		if validBranchName(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
