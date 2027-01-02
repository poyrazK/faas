package wsync

import (
	"strings"
)

// Ignorer tells whether a path is skipped: a Matcher, or its Walk.
type Ignorer interface {
	Ignored(rel string, isDir bool) bool
}

// Walk answers Ignored for many paths that come in a tree's order, as a
// manifest or git ls-files lists them. It tests a directory's own name once
// and not again for each path beneath it, which on a large tree is most of
// the work. Any order gives the right answers. It remembers only the last
// path's directories, so an untrusted list costs it no memory. It is for one
// goroutine, and m must not change meanwhile.
func (m *Matcher) Walk() *WalkMatcher { return &WalkMatcher{m: m} }

// WalkMatcher is Matcher.Walk's answer.
type WalkMatcher struct {
	m *Matcher
	// dirs are the names of the last path's directories tested so far, from
	// the top; skipped says the last of them is ignored.
	dirs    []string
	skipped bool
}

// Ignored is Matcher.Ignored.
func (w *WalkMatcher) Ignored(rel string, isDir bool) bool {
	parts := strings.Split(rel, "/")
	parents := parts[:len(parts)-1]
	same := 0
	for same < len(w.dirs) && same < len(parents) && w.dirs[same] == parents[same] {
		same++
	}
	if w.skipped && same == len(w.dirs) {
		return true
	}
	w.dirs, w.skipped = parents[:same], false
	for same < len(parents) {
		same++
		w.dirs = parents[:same]
		if w.m.ignoredOne(w.dirs, true) {
			w.skipped = true
			return true
		}
	}
	return w.m.ignoredOne(parts, isDir)
}
