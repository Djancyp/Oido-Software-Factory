// Package board holds the board's pure logic: fractional ordering keys and
// project key derivation (docs/architecture/board.md, ADR-B02).
package board

import (
	"errors"
	"regexp"
	"strings"
)

// digits are base 62 in byte order, matching Postgres COLLATE "C".
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// RebalanceLen: past this, rewrite the column's keys. New tasks prepend, so
// the API rebalances a column (rewrite_task_positions, migration 000033) when
// a new top key, or a moved task's key, would pass it.
const RebalanceLen = 50

var ErrBadKeys = errors.New("board: invalid position keys")

// ValidKey reports whether k is a stored position key: non-empty base 62,
// not ending in '0'.
func ValidKey(k string) bool { return k != "" && valid(k) }

// KeyBetween returns a key strictly between a and b. "" means unbounded
// (a="" → before everything, b="" → after everything). Valid keys are
// non-empty base-62 strings not ending in '0'; that invariant guarantees a
// key always exists between any two of them, and every result keeps it.
func KeyBetween(a, b string) (string, error) {
	if !valid(a) || !valid(b) || (a != "" && b != "" && a >= b) {
		return "", ErrBadKeys
	}
	switch {
	case b == "" && a != "":
		return after(a), nil
	case a == "" && b != "":
		return before(b), nil
	}
	return midpoint(a, b), nil
}

// after/before step one digit at the open end instead of halving, so
// appending or prepending grows keys by one char per ~61 inserts.
func after(a string) string {
	if a == "" { // only reached past a run of 'z'
		return "1"
	}
	if i := strings.IndexByte(digits, a[0]); i < len(digits)-1 {
		return string(digits[i+1])
	}
	return a[:1] + after(a[1:])
}

func before(b string) string {
	switch i := strings.IndexByte(digits, b[0]); {
	case i > 1:
		return string(digits[i-1])
	case i == 0: // b[1:] non-empty: valid keys don't end in '0'
		return "0" + before(b[1:])
	case len(b) > 1: // "1…" → "1"
		return "1"
	default: // "1" → "0z"
		return "0z"
	}
}

func valid(k string) bool {
	if k == "" {
		return true
	}
	if k[len(k)-1] == '0' {
		return false
	}
	for i := 0; i < len(k); i++ {
		if strings.IndexByte(digits, k[i]) < 0 {
			return false
		}
	}
	return true
}

// midpoint assumes a < b (b == "" = +inf); a is read as if right-padded with '0'.
func midpoint(a, b string) string {
	if b != "" {
		n := 0
		for n < len(b) && at(a, n) == b[n] {
			n++
		}
		if n > 0 {
			return b[:n] + midpoint(suffix(a, n), b[n:])
		}
	}
	da := 0
	if a != "" {
		da = strings.IndexByte(digits, a[0])
	}
	db := len(digits)
	if b != "" {
		db = strings.IndexByte(digits, b[0])
	}
	if db-da > 1 {
		return string(digits[(da+db+1)/2])
	}
	// adjacent digits: b's first digit alone fits if b is longer
	if len(b) > 1 {
		return b[:1]
	}
	return string(digits[da]) + midpoint(suffix(a, 1), "")
}

func at(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return '0'
}

func suffix(s string, n int) string {
	if n >= len(s) {
		return ""
	}
	return s[n:]
}

var keyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}$`)
var nonAlnum = regexp.MustCompile(`[^A-Z0-9]+`)

// ProjectKey derives a task-id prefix from a project name ("Oido Software
// Factory" → "OSF"). Must stay in step with the backfill in migration 000002.
func ProjectKey(name string) string {
	var words []string
	for _, w := range nonAlnum.Split(strings.ToUpper(name), -1) {
		if w != "" {
			words = append(words, w)
		}
	}
	var k string
	if len(words) >= 2 {
		for _, w := range words {
			k += w[:1]
		}
	} else if len(words) == 1 {
		k = words[0][:min(3, len(words[0]))]
	}
	k = strings.TrimLeft(k, "0123456789")
	k = k[:min(10, len(k))]
	if !keyRe.MatchString(k) {
		return "PRJ"
	}
	return k
}
