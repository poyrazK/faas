package journeys

import (
	"testing"
	"time"
)

// TestPreviewComments covers preview comments without a pull request
// (ADR-20270101170000); the comment page is covered by unit tests.
func TestPreviewComments(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "preview-comments")
	slug, _ := tg.deployProbe(t, "comments")
	s := newStory(t)
	s.step("starts_empty", func(t *testing.T) {
		got := object(t, tg.ok(t, time.Minute, "preview", "comments", "--app", slug).stdout)
		if comments, ok := got["comments"].([]any); !ok || len(comments) != 0 {
			t.Fatalf("comments: %s", compact(got))
		}
	})
	s.step("link_needs_a_preview", func(t *testing.T) {
		if res := tg.run(t, time.Minute, "preview", "comments", "link", "--app", slug, "--pr", "1"); res.exit == 0 || res.problemCode() != "preview_not_serving" {
			t.Fatalf("link without a preview: exit %d, %s", res.exit, res.problem())
		}
	})
	s.step("revoke_without_links", func(t *testing.T) {
		if got := object(t, tg.ok(t, time.Minute, "preview", "comments", "revoke", "--app", slug).stdout); got["revoked"] != float64(0) {
			t.Fatalf("revoked: %s", compact(got))
		}
	})
}
