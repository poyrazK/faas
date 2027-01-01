package journeys

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestVisualCheck compares the probe's status page across releases
// (ADR-20261229210000). /version prints the version, so a release with another
// one looks different, and a release of the same one does not.
func TestVisualCheck(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "visual-checks")
	slug, _ := tg.deployProbe(t, "visual")
	tg.ok(t, time.Minute, "app", slug, "--no-require-authn") // The browser has no key.
	s := newStory(t)
	result := func(t *testing.T, release string) map[string]any {
		t.Helper()
		var check map[string]any
		deadline := time.Now().Add(8 * time.Minute)
		for {
			// The check exists once the release is live and the worker saw it.
			if res := tg.run(t, time.Minute, "release", "visual", release, "--app", slug); res.exit == 0 {
				if check = object(t, res.stdout); str(check, "state") != "pending" {
					return check
				}
			} else if res.problemCode() != "not_found" {
				t.Fatalf("release visual %s: exit %d, %s", release, res.exit, res.problem())
			}
			if time.Now().After(deadline) {
				t.Fatalf("no result for %s: %s", release, compact(check))
			}
			time.Sleep(5 * time.Second)
		}
	}

	s.step("turns_on", func(t *testing.T) {
		settings := object(t, tg.ok(t, time.Minute, "release", "visual-check", "--app", slug, "--pages", "/version", "--hold").stdout)
		if settings["enabled"] != true || settings["hold"] != true {
			t.Fatalf("settings: %s", compact(settings))
		}
	})
	s.step("first_check_finishes", func(t *testing.T) {
		tg.deployVersion(t, slug, "v2", "--rollout", "immediate")
		if check := result(t, "v2"); str(check, "state") != "unchanged" && str(check, "state") != "first" && str(check, "state") != "changed" {
			t.Fatalf("first check: %s", compact(check))
		}
	})
	s.step("changed_page_waits", func(t *testing.T) {
		releaseNoWait(t, tg, slug, "v3")
		check := result(t, "v3")
		if str(check, "state") != "changed" || check["holding"] != true {
			t.Fatalf("changed release: %s", compact(check))
		}
		dir := t.TempDir()
		tg.ok(t, time.Minute, "release", "visual", "v3", "--app", slug, "--save", dir)
		if raw, err := os.ReadFile(filepath.Join(dir, "1-difference.jpg")); err != nil || len(raw) < 100 {
			t.Fatalf("saved difference: %d bytes, %v", len(raw), err)
		}
	})
	s.step("accepted_release_goes_on", func(t *testing.T) {
		check := object(t, tg.ok(t, time.Minute, "release", "visual", "v3", "--app", slug, "--accept", "--comment", "e2e-journeys").stdout)
		if check["holding"] != false || str(check, "accepted_by") == "" {
			t.Fatalf("accepted check: %s", compact(check))
		}
	})
}
