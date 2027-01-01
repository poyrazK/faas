package journeys

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestIssuesAutoCapture is the automatic capture step of the Issues journey
// (ADR-20261223211542): a new Express app with no SDK and no setting gets an
// issue for each unhandled error. The issue carries the route pattern and
// never the real URL; a 4xx opens nothing; capture still works after a park
// and wake; an uncaught error that kills the process is reported; and
// turning the setting off stops the running app's events. New apps start
// with capture on only while the issue_auto_capture platform flag is on for
// the account, so the journey skips when the app came up without it.
func TestIssuesAutoCapture(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "issues")
	skipHidden(t, hidden, "issue-ingest")
	slug := tg.app(t, "issues-auto")
	// Not a real identifier: it must never show up in an issue.
	privateID := "private-" + tg.runID
	s := newStory(t)

	var base, issueID string
	if !s.step("deploy", func(t *testing.T) {
		receipt := tg.deploy(t, slug, "--path", fixtureSource(t, "issue-capture"))
		if base = strings.TrimRight(str(receipt, "app_url"), "/"); base == "" {
			base = tg.appURL(slug)
		}
	}) {
		return
	}
	setting := str(object(t, tg.ok(t, time.Minute, "app", slug).stdout), "effective_limits.issue_capture")
	if setting == "" {
		t.Skip("the new app has no issue_capture: automatic capture is not released to this account (platform flag issue_auto_capture)")
	}
	if !s.step("on_by_default", func(t *testing.T) {
		r := get(base + "/")
		if got := str(object(t, tg.ok(t, time.Minute, "debug", "issue", "capture", "get", "--app", slug).stdout), "setting"); got != setting {
			t.Fatalf("debug issue capture get answers %q, the app says %q", got, setting)
		}
		if setting != "auto" || r.status != http.StatusOK || str(jsonBody(t, r), "capture") != "1" {
			t.Fatalf("issue_capture is %q and the app answers %s", setting, r)
		}
	}) {
		return
	}
	if !s.step("request_error_opens_issue", func(t *testing.T) {
		if r := get(base + "/orders/" + privateID + "?email=" + privateID); r.status != http.StatusInternalServerError {
			t.Fatalf("GET /orders/:id: %s", r)
		}
		issueID = str(waitCapturedIssue(t, tg, slug, "TypeError", 1), "id")
	}) {
		return
	}
	s.check("occurrence_shape", func(t *testing.T) {
		detail := issueDetail(t, tg, slug, issueID)
		events := issueObjects(field(detail, "events"))
		if len(events) == 0 {
			t.Fatalf("issue %s has no occurrences: %s", issueID, compact(detail))
		}
		e := events[0]
		if str(e, "exception_type") != "TypeError" || str(e, "message") != "order lookup failed" ||
			str(e, "route") != "/orders/:id" || num(e, "http_status") != 500 {
			t.Fatalf("occurrence: %s", compact(e))
		}
		whole, err := json.Marshal(detail)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(whole), privateID) {
			t.Fatalf("the issue holds the request's real URL: %s", whole)
		}
	})
	s.check("groups_after_park_and_wake", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "app", "park", slug)
		waitParked(t, tg, slug)
		if r := get(base + "/orders/7"); r.status != http.StatusInternalServerError {
			t.Fatalf("first request after park: %s", r)
		}
		if id := str(waitCapturedIssue(t, tg, slug, "TypeError", 2), "id"); id != issueID {
			t.Fatalf("the same error opened %s, want %s", id, issueID)
		}
	})
	s.check("crash_opens_issue", func(t *testing.T) {
		get(base + "/crash")
		waitCapturedIssue(t, tg, slug, "RangeError", 1)
	})
	s.check("client_error_opens_nothing", func(t *testing.T) {
		eventually(t, "the app back after its crash", time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/teapot")
			return r.status == http.StatusTeapot, r.String()
		})
		time.Sleep(15 * time.Second)
		if it := capturedIssue(t, tg, slug, "SyntaxError"); it != nil {
			t.Fatalf("a 418 opened an issue: %s", compact(it))
		}
	})
	s.check("off_stops_running_app", func(t *testing.T) {
		tg.ok(t, time.Minute, "debug", "issue", "capture", "disable", "--app", slug)
		before := num(capturedIssue(t, tg, slug, "TypeError"), "event_count")
		if r := get(base + "/orders/8"); r.status != http.StatusInternalServerError {
			t.Fatalf("GET /orders/:id: %s", r)
		}
		time.Sleep(20 * time.Second)
		if after := num(capturedIssue(t, tg, slug, "TypeError"), "event_count"); after != before {
			t.Fatalf("capture is off, but the issue went from %v to %v occurrences", before, after)
		}
	})
}

// capturedIssue finds the app's issue for an exception type.
func capturedIssue(t *testing.T, tg *target, slug, exceptionType string) map[string]any {
	t.Helper()
	doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
	for _, it := range issueObjects(field(doc, "items")) {
		if strings.HasPrefix(str(it, "title"), exceptionType) {
			return it
		}
	}
	return nil
}

func waitCapturedIssue(t *testing.T, tg *target, slug, exceptionType string, events float64) map[string]any {
	t.Helper()
	var found map[string]any
	eventually(t, "a "+exceptionType+" issue", 90*time.Second, 5*time.Second, func() (bool, string) {
		found = capturedIssue(t, tg, slug, exceptionType)
		return found != nil && num(found, "event_count") >= events, compact(found)
	})
	return found
}
