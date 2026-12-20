package ghsync

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Text references between GitHub and the board (docs/architecture/agent-queue.md step 5).

// "blocked by #12", "Depends on: #3, #4", "blocked by owner/repo#7" (same repo only).
var (
	blockedRe = regexp.MustCompile(`(?i)\b(?:blocked\s+by|depends\s+on)\s*:?\s*((?:(?:[\w.-]+/[\w.-]+)?#\d+[\s,]*(?:and\s+)?)+)`)
	refRe     = regexp.MustCompile(`(?:([\w.-]+/[\w.-]+))?#(\d+)`)
	keyRe     = regexp.MustCompile(`\b([A-Za-z][A-Za-z0-9]{1,9})-(\d+)\b`)
)

// BlockedBy returns the issue numbers in repo (owner/name) that body says
// this issue is blocked by / depends on, sorted, without duplicates.
func BlockedBy(body, repo string) []int {
	var out []int
	for _, m := range blockedRe.FindAllStringSubmatch(body, -1) {
		for _, r := range refRe.FindAllStringSubmatch(m[1], -1) {
			if r[1] != "" && !strings.EqualFold(r[1], repo) {
				continue // another repo: its issues aren't on this board
			}
			if n, err := strconv.Atoi(r[2]); err == nil && n > 0 && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	slices.Sort(out)
	return out
}

// TaskRef is a board key like OSF-42.
type TaskRef struct {
	Key    string
	Number int
}

// TaskRefs finds board keys in PR titles and branch names ("OSF-42: fix",
// "osf-42-fix-login"). Keys are upper-cased; callers match them against
// the projects that have the repo, so stray matches ("UTF-8") find nothing.
func TaskRefs(texts ...string) []TaskRef {
	var out []TaskRef
	for _, t := range texts {
		for _, m := range keyRe.FindAllStringSubmatch(t, -1) {
			n, err := strconv.Atoi(m[2])
			ref := TaskRef{strings.ToUpper(m[1]), n}
			if err == nil && n > 0 && !slices.Contains(out, ref) {
				out = append(out, ref)
			}
		}
	}
	return out
}
