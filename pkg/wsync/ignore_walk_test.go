package wsync

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// TestWalkMatcherMatchesMatcher: whatever the order of the paths, Walk answers
// what Matcher answers.
func TestWalkMatcherMatchesMatcher(t *testing.T) {
	names := []string{"a", "b", "build", "keep", "x.log", ".git", "src", "a.go"}
	lines := []string{"build/", "*.log", "!keep/*.log", "/a/b", "src/**/x.log", "!/a/build/", "/b/*", "!/b/keep", "a.go/"}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		var picked []string
		for _, l := range lines {
			if rng.IntN(2) == 0 {
				picked = append(picked, l)
			}
		}
		m, err := NewMatcher(picked)
		if err != nil {
			t.Fatal(err)
		}
		w := m.Walk()
		for range 300 {
			parts := make([]string, 1+rng.IntN(5))
			for i := range parts {
				parts[i] = names[rng.IntN(len(names))]
			}
			p, isDir := strings.Join(parts, "/"), rng.IntN(2) == 0
			if got, want := w.Ignored(p, isDir), m.Ignored(p, isDir); got != want {
				t.Fatalf("patterns %q: Ignored(%q, %t) = %t, want %t", picked, p, isDir, got, want)
			}
		}
	}
}
