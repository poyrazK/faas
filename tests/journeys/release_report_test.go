package journeys

import (
	"testing"
	"time"
)

// TestReleaseReport releases twice, rolls the second release back and reads
// the report (ADR-20261225200000): two releases, one failed, and a time to
// recover.
func TestReleaseReport(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "release-report")
	slug, base := tg.deployProbe(t, "report")
	s := newStory(t)

	s.step("counts_releases", func(t *testing.T) {
		tg.deployVersion(t, slug, "v2", "--rollout", "immediate")
		expectVersion(t, base, "v2", 2*time.Minute)
		report := object(t, tg.ok(t, time.Minute, "release", "report", "--app", slug, "--days", "1").stdout)
		if num(report, "current.releases") != 2 || num(report, "current.failed") != 0 || num(report, "previous.releases") != 0 {
			t.Fatalf("report after two releases: %s", compact(report))
		}
	})
	s.step("rollback_is_a_failed_release", func(t *testing.T) {
		tg.ok(t, 5*time.Minute, "rollback", slug, "--yes")
		expectVersion(t, base, "v1", 3*time.Minute)
		eventually(t, "the report counts the rollback", 2*time.Minute, 5*time.Second, func() (bool, string) {
			report := object(t, tg.ok(t, time.Minute, "release", "report", "--app", slug, "--days", "1").stdout)
			return num(report, "current.releases") == 2 && num(report, "current.failed") == 1 &&
				num(report, "current.failure_percent") == 50 && field(report, "current.recovery_seconds") != nil, compact(report)
		})
	})
	s.check("account_report_lists_the_app", func(t *testing.T) {
		report := object(t, tg.ok(t, time.Minute, "release", "report", "--days", "1").stdout)
		apps, _ := field(report, "apps").([]any)
		for _, a := range apps {
			if str(a, "app") == slug {
				return
			}
		}
		t.Fatalf("the account's report lacks %s: %s", slug, compact(report))
	})
}
