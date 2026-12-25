package journeys

import (
	"strings"
	"testing"
	"time"
)

// TestReleaseNotes reads the notes of the second of two releases
// (ADR-20261225190000). The probe is not deployed from GitHub, so the notes
// must say why there are no commits, still list the changes, and refuse a
// summary instead of spending AI allowance on nothing.
func TestReleaseNotes(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "release-notes")
	slug, _ := tg.deployProbe(t, "notes")
	s := newStory(t)

	s.step("first_release_has_nothing_before_it", func(t *testing.T) {
		notes := object(t, tg.ok(t, time.Minute, "release", "notes", "v1", "--app", slug).stdout)
		if notes["commits_known"] != false || !strings.Contains(str(notes, "commits_note"), "no earlier release") {
			t.Fatalf("notes of the first release: %s", compact(notes))
		}
	})
	s.step("second_release_lists_its_changes", func(t *testing.T) {
		tg.deployVersion(t, slug, "v2", "--rollout", "immediate")
		notes := object(t, tg.ok(t, time.Minute, "release", "notes", "v2", "--app", slug).stdout)
		if field(notes, "changes.from") == nil || str(notes, "commits_note") == "" || notes["commits_known"] != false {
			t.Fatalf("notes of the second release: %s", compact(notes))
		}
	})
	s.check("no_summary_without_commits", func(t *testing.T) {
		res := tg.run(t, time.Minute, "release", "notes", "v2", "--app", slug, "--summary")
		if res.exit == 0 || res.problemCode() != "release_notes_commits_unavailable" {
			t.Fatalf("summary: exit %d, %s; want release_notes_commits_unavailable", res.exit, res.problem())
		}
	})
}
