// Package ghsync holds the pure parts of GitHub issue sync
// (docs/architecture/github-issues.md ADR-I03): the three-way merge between
// a task, its issue and the last state both agreed on.
package ghsync

import (
	"slices"
)

// Fields are what syncs between a task and an issue. Closed = the task is
// in a 'done' status / the issue is closed. Labels are a set of tag/label
// names, kept sorted and unique (Normalize).
type Fields struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Closed bool     `json:"closed"`
	Labels []string `json:"labels"`
}

// Normalize sorts and dedupes Labels, and makes nil an empty set, so Fields
// compare and serialise consistently.
func (f Fields) Normalize() Fields {
	l := slices.Clone(f.Labels)
	slices.Sort(l)
	f.Labels = slices.Compact(l)
	if f.Labels == nil {
		f.Labels = []string{}
	}
	return f
}

// Changes names the fields that differ; nil Labels = unchanged.
type Changes struct {
	Title  *string
	Body   *string
	Closed *bool
	Labels []string // full new set when changed (GitHub replaces the set)
}

func (c Changes) Empty() bool {
	return c.Title == nil && c.Body == nil && c.Closed == nil && c.Labels == nil
}

// Result of Merge. Apply Local to the task, send Remote to GitHub; once
// GitHub has accepted Remote (or it is empty), Merged is the new snapshot.
type Result struct {
	Merged Fields
	Local  Changes // task must change to reach Merged
	Remote Changes // issue must change to reach Merged
}

// Merge combines both sides relative to snap:
//   - scalar fields: a remote change wins (also over a concurrent local
//     change: "last change on GitHub wins"); otherwise the local value.
//   - labels merge as sets: remote additions/removals since snap are applied
//     on top of local, so concurrent edits on both sides survive.
//
// An echo of our own push (remote == snap == local) yields no changes.
func Merge(snap, local, remote Fields) Result {
	snap, local, remote = snap.Normalize(), local.Normalize(), remote.Normalize()
	m := Fields{
		Title:  pick(snap.Title, local.Title, remote.Title),
		Body:   pick(snap.Body, local.Body, remote.Body),
		Closed: pick(snap.Closed, local.Closed, remote.Closed),
		Labels: mergeSets(snap.Labels, local.Labels, remote.Labels),
	}
	return Result{Merged: m, Local: diff(local, m), Remote: diff(remote, m)}
}

func pick[T comparable](snap, local, remote T) T {
	if remote != snap {
		return remote
	}
	return local
}

// (local ∪ (remote − snap)) − (snap − remote); inputs sorted and unique.
func mergeSets(snap, local, remote []string) []string {
	in := func(s []string, v string) bool { _, ok := slices.BinarySearch(s, v); return ok }
	out := []string{}
	for _, v := range local {
		if in(remote, v) || !in(snap, v) { // not removed on GitHub
			out = append(out, v)
		}
	}
	for _, v := range remote {
		if !in(snap, v) && !in(local, v) { // added on GitHub
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

func diff(from, to Fields) Changes {
	var c Changes
	if from.Title != to.Title {
		c.Title = &to.Title
	}
	if from.Body != to.Body {
		c.Body = &to.Body
	}
	if from.Closed != to.Closed {
		c.Closed = &to.Closed
	}
	if !slices.Equal(from.Labels, to.Labels) {
		c.Labels = to.Labels
	}
	return c
}
