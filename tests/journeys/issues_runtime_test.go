package journeys

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestIssuesRuntimeFailures is the runtime-failure step of the Issues
// journey (ADR-20261215205834): with no SDK, an app that runs out of memory
// gets a RuntimeOutOfMemory issue, and its occurrence carries the instance's
// last log lines once the log archive has them. The probe is deployed at
// --size small (256 MB) and its /grow route holds 128 MB per call (384 MB at
// most), so the call after the plan is full passes it. Runtime failure issues are opened only while the
// issue_runtime_failures platform flag is on for the account: when the kill
// is recorded but no issue appears, the step skips as not released.
func TestIssuesRuntimeFailures(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "issues")
	skipHidden(t, hidden, "issue-ingest")
	slug := tg.app(t, "issues-runtime")
	marker := "issues-runtime-" + tg.runID
	if len(marker) > 64 {
		marker = marker[:64]
	}
	s := newStory(t)

	var base, issueID string
	var ramMB int
	if !s.step("deploy_small", func(t *testing.T) {
		receipt := tg.deployVersion(t, slug, "v1", "--size", "small")
		if base = strings.TrimRight(str(receipt, "app_url"), "/"); base == "" {
			base = tg.appURL(slug)
		}
		if ramMB = int(num(object(t, tg.ok(t, time.Minute, "app", slug).stdout), "ram_mb")); ramMB < 128 || ramMB > 256 {
			t.Fatalf("app %s reports ram_mb %d: /grow holds at most 384 MB, so the plan must be 256 MB or less", slug, ramMB)
		}
	}) {
		return
	}
	if !s.step("out_of_memory", func(t *testing.T) {
		// The call that passes the plan is killed mid-response; its answer
		// does not matter, the recorded kill does.
		for i := 0; i < ramMB/128+1; i++ {
			get(fmt.Sprintf("%s/grow?mb=128&marker=%s", base, marker))
		}
		eventually(t, "the OOM kill recorded", 3*time.Minute, 10*time.Second, func() (bool, string) {
			doc := object(t, tg.ok(t, time.Minute, "debug", "status", slug).stdout)
			return num(doc, "oom_kills_total") > 0, compact(field(doc, "oom_kills"))
		})
	}) {
		return
	}
	if !s.step("oom_issue", func(t *testing.T) {
		deadline := time.Now().Add(3 * time.Minute)
		for issueID == "" {
			doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
			for _, it := range issueObjects(field(doc, "items")) {
				if strings.HasPrefix(str(it, "title"), "Out of memory: the app used ") {
					issueID = str(it, "id")
				}
			}
			if issueID == "" && time.Now().After(deadline) {
				t.Skip("the OOM kill opened no issue: runtime failure issues are not released to this account (platform flag issue_runtime_failures)")
			}
			if issueID == "" {
				time.Sleep(15 * time.Second)
			}
		}
	}) {
		return
	}
	s.check("oom_issue_shape", func(t *testing.T) {
		detail := issueDetail(t, tg, slug, issueID)
		events := issueObjects(field(detail, "events"))
		if len(events) == 0 {
			t.Fatalf("issue %s has no occurrences: %s", issueID, compact(detail))
		}
		e := events[0]
		if str(e, "source_kind") != "runtime" || str(e, "exception_type") != "RuntimeOutOfMemory" ||
			str(e, "grouping_strategy") != "runtime-v1" || !strings.Contains(str(e, "message"), fmt.Sprintf("of its %d MB plan", ramMB)) {
			t.Fatalf("occurrence: %s", compact(e))
		}
	})
	s.check("oom_log_lines", func(t *testing.T) {
		// The archive ships every five minutes; the occurrence waits for it
		// and gives up 15 minutes after the failure.
		eventually(t, "the last log lines attached", 17*time.Minute, 30*time.Second, func() (bool, string) {
			detail := issueDetail(t, tg, slug, issueID)
			events := issueObjects(field(detail, "events"))
			if len(events) == 0 {
				return false, "no occurrences"
			}
			logs := field(events[0], "runtime_logs")
			switch str(logs, "status") {
			case "attached":
			case "none":
				t.Fatalf("the occurrence recorded that no lines were archived: %s", compact(logs))
			default:
				return false, compact(logs)
			}
			for _, line := range issueObjects(field(logs, "lines")) {
				if strings.Contains(str(line, "line"), "e2e-probe-marker "+marker) {
					return true, ""
				}
			}
			t.Fatalf("the attached lines lack the probe's marker %q: %s", marker, compact(logs))
			return false, ""
		})
	})
}
