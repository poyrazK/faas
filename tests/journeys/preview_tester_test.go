package journeys

import (
	"testing"
	"time"
)

// TestPreviewTester covers what an account without an AI integration sees of
// the preview tester (ADR-20270101160000). A real test costs model usage, so
// unit tests cover it.
func TestPreviewTester(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "preview-tester")
	slug, _ := tg.deployProbe(t, "tester")
	s := newStory(t)
	s.step("starts_off", func(t *testing.T) {
		if got := object(t, tg.ok(t, time.Minute, "preview", "tester", "--app", slug).stdout); got["enabled"] != false {
			t.Fatalf("settings: %s", compact(got))
		}
	})
	s.step("needs_settings_first", func(t *testing.T) {
		if res := tg.run(t, time.Minute, "preview", "test", "--app", slug, "--pr", "1", "--no-wait"); res.exit == 0 || res.problemCode() != "preview_tester_off" {
			t.Fatalf("test without settings: exit %d, %s", res.exit, res.problem())
		}
	})
	s.step("settings_need_an_ai_integration", func(t *testing.T) {
		if res := tg.run(t, time.Minute, "preview", "tester", "--app", slug, "--integration", "00000000-0000-4000-8000-000000000000", "--model", "none"); res.exit == 0 {
			t.Fatalf("saved an integration that does not exist: %s", res.stdout)
		}
	})
}
