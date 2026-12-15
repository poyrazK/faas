package journeys

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// issuesExceptionType names the instrumented failure the journey reports.
// Issues are per app and the app is fresh each run, so a fixed name never
// collides with an earlier run.
const issuesExceptionType = "E2EJourneyExportError"

// TestIssues is the Gregale Issues journey (ADR-1111 onward): what a
// customer does to report exceptions from a deployed app and triage them.
// The journey is the instrumented process: like an SDK reporter, it posts
// to the public ingest endpoints with deployment-bound g_issue_ tokens, so
// it needs no SDK package and works on any plan that has Issues.
//
// Steps: deploy v1, mint its ingest token, report an exception (202), a
// retry of the same payload is a duplicate, a changed payload under the
// same event id is refused (409), the ingest token cannot read issues, the
// occurrence is grouped into an open issue, an app webhook subscribes to
// lifecycle events, deploy v2 and report the same failure from it with a
// different line number (same issue, both releases in its history), assign
// to the caller (`--assignee me` lists it), resolve in v2, a new
// occurrence in v2 reopens it as a regression, ignore then reopen, the
// webhook receives the lifecycle events, an OTLP log export becomes its
// own issue, gateway-observed HTTP 5xx become an HTTP issue, the two
// releases compare, frequency and compound alert rules deliver their
// webhooks, an ownership rule assigns a new issue to a team, a saved view
// lists the open issue, a split rule moves one route's occurrences to a
// branch, and a revoked token is refused. The in-app steps are the Issues
// beta checks (ADR-20261207194149).
func TestIssues(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	skipHidden(t, hidden, "issues")
	skipHidden(t, hidden, "issue-ingest")
	slug := tg.app(t, "issues")
	top := t
	ingestPath := "/v1/apps/" + slug + "/issue-events"
	s := newStory(t)

	var depA, depB, tokenA, tokenAID, tokenB, issueID, webhookID string
	var first map[string]any

	if !s.step("deploy_v1", func(t *testing.T) {
		depA = str(tg.deployVersion(t, slug, "v1"), "id")
		if depA == "" {
			t.Fatal("the deploy receipt carries no deployment id")
		}
	}) {
		return
	}
	if !s.step("ingest_token", func(t *testing.T) {
		tokenA, tokenAID = issueToken(t, top, tg, slug, depA, "a")
	}) {
		return
	}
	if !s.step("report_exception", func(t *testing.T) {
		first = issueEvent(t, "could not format the export date", 41)
		res := tg.apiCall(http.MethodPost, ingestPath, first, tokenA)
		doc := issueIngestOK(t, res)
		issueID = str(doc, "issue_id")
		if issueID == "" || str(doc, "event_id") != str(first, "event_id") || field(doc, "duplicate") == true {
			t.Fatalf("ingest answer: %s", compact(doc))
		}
	}) {
		return
	}
	s.check("retry_is_duplicate", func(t *testing.T) {
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, first, tokenA))
		if field(doc, "duplicate") != true || str(doc, "issue_id") != issueID {
			t.Fatalf("a retry of the same payload must be a duplicate of %s: %s", issueID, compact(doc))
		}
	})
	s.check("changed_payload_conflicts", func(t *testing.T) {
		changed := issueEvent(t, "a different message", 41)
		changed["event_id"] = first["event_id"]
		res := tg.apiCall(http.MethodPost, ingestPath, changed, tokenA)
		if res.status != http.StatusConflict || !strings.Contains(string(res.body), "issue_event_conflict") {
			t.Fatalf("a reused event id with a changed payload must be refused 409 issue_event_conflict: %s", res)
		}
	})
	s.check("ingest_token_cannot_read", func(t *testing.T) {
		res := tg.apiCall(http.MethodGet, "/v1/apps/"+slug+"/issues", nil, tokenA)
		if res.status == http.StatusOK || res.status/100 != 4 {
			t.Fatalf("an ingest token must not read issues: %s", res)
		}
	})
	if !s.step("grouped", func(t *testing.T) {
		it := findIssue(t, tg, slug, issueID)
		if it == nil {
			t.Fatalf("issue %s is not in the app's issue list", issueID)
		}
		if !strings.HasPrefix(str(it, "title"), issuesExceptionType) || str(it, "state") != "open" || num(it, "event_count") != 1 {
			t.Fatalf("issue %s: %s", issueID, compact(it))
		}
	}) {
		return
	}
	s.check("webhook_subscribed", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "webhook", "create", "--app", slug,
			"--target-url", tg.appURL(slug)+"/cron", "--retry-policy", "none",
			"--event", "issue.assigned", "--event", "issue.resolved", "--event", "issue.regressed",
			"--event", "issue.reopened", "--event", "issue.ignored").stdout)
		if webhookID = str(doc, "id"); webhookID == "" {
			t.Fatalf("webhook create printed no id: %s", compact(doc))
		}
		if secret := str(doc, "webhook_secret"); secret != "" {
			tg.addSensitive(secret)
		}
	})
	if !s.step("deploy_v2", func(t *testing.T) {
		depB = str(tg.deployVersion(t, slug, "v2"), "id")
		if depB == "" || depB == depA {
			t.Fatalf("v2 deployment id %q (v1 %q)", depB, depA)
		}
		tokenB, _ = issueToken(t, top, tg, slug, depB, "b")
	}) {
		return
	}
	s.check("same_failure_across_releases", func(t *testing.T) {
		// A different line in the same function: grouping ignores line numbers.
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEvent(t, "could not format the export date", 57), tokenB))
		if str(doc, "issue_id") != issueID {
			t.Fatalf("the same failure from v2 opened %s, want issue %s", str(doc, "issue_id"), issueID)
		}
		detail := issueDetail(t, tg, slug, issueID)
		releases := map[string]bool{}
		for _, r := range issueObjects(field(detail, "releases")) {
			releases[str(r, "deployment_id")] = true
		}
		if num(detail, "issue.event_count") != 2 || !releases[depA] || !releases[depB] {
			t.Fatalf("issue after v2 has %v events and releases %v; want 2 events from %s and %s",
				num(detail, "issue.event_count"), releases, depA, depB)
		}
	})
	s.check("assign_to_me", func(t *testing.T) {
		me := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "id")
		if me == "" {
			t.Fatal("whoami printed no account id")
		}
		out := object(t, tg.ok(t, time.Minute, "debug", "issue", "assign", issueID, "--app", slug, "--assignee", me).stdout)
		if str(out, "assignee_account_id") != me {
			t.Fatalf("assign: %s", compact(out))
		}
		mine := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug, "--assignee", "me").stdout)
		if !hasIssue(mine, issueID) {
			t.Fatalf("`--assignee me` does not list %s: %s", issueID, compact(field(mine, "items")))
		}
	})
	if !s.step("resolve_in_v2", func(t *testing.T) {
		out := object(t, tg.ok(t, time.Minute, "debug", "issue", "resolve", issueID, "--app", slug, "--release", depB).stdout)
		if str(out, "state") != "resolved" || str(out, "fixed_deployment_id") != depB {
			t.Fatalf("resolve: %s", compact(out))
		}
	}) {
		return
	}
	s.check("regression_reopens", func(t *testing.T) {
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEvent(t, "could not format the export date", 57), tokenB))
		if str(doc, "issue_id") != issueID || field(doc, "regressed") != true {
			t.Fatalf("a new occurrence in the fixing release must regress %s: %s", issueID, compact(doc))
		}
		it := findIssue(t, tg, slug, issueID)
		if str(it, "state") != "open" || num(it, "regression_count") < 1 {
			t.Fatalf("after the regression: %s", compact(it))
		}
	})
	s.check("ignore_then_reopen", func(t *testing.T) {
		until := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
		out := object(t, tg.ok(t, time.Minute, "debug", "issue", "ignore", issueID, "--app", slug, "--until", until).stdout)
		if str(out, "state") != "ignored" {
			t.Fatalf("ignore: %s", compact(out))
		}
		out = object(t, tg.ok(t, time.Minute, "debug", "issue", "reopen", issueID, "--app", slug).stdout)
		if str(out, "state") != "open" {
			t.Fatalf("reopen: %s", compact(out))
		}
	})
	s.check("activity_recorded", func(t *testing.T) {
		seen := map[string]bool{}
		for _, a := range issueObjects(field(issueDetail(t, tg, slug, issueID), "activity")) {
			seen[str(a, "action")] = true
		}
		for _, want := range []string{"assigned", "resolved", "regressed", "ignored", "reopened"} {
			if !seen[want] {
				t.Fatalf("issue activity has no %q entry: %v", want, seen)
			}
		}
	})
	s.check("webhook_delivered", func(t *testing.T) {
		if webhookID == "" {
			t.Skip("no webhook (webhook_subscribed failed)")
		}
		want := []string{"issue.assigned", "issue.resolved", "issue.regressed", "issue.ignored", "issue.reopened"}
		eventually(t, "issue lifecycle webhooks delivered", 3*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "webhook", "deliveries", "--app", slug, webhookID, "--all")
			if res.exit != 0 {
				return false, res.problem()
			}
			delivered := map[string]string{}
			for _, d := range issueObjects(field(object(t, res.stdout), "deliveries")) {
				if delivered[str(d, "event")] != "succeeded" {
					delivered[str(d, "event")] = str(d, "status")
				}
			}
			for _, ev := range want {
				if delivered[ev] != "succeeded" {
					return false, fmt.Sprint(delivered)
				}
			}
			return true, ""
		})
	})
	s.check("otlp_logs", func(t *testing.T) {
		const otlpType = "E2EJourneyOTLPError"
		res := tg.apiCall(http.MethodPost, ingestPath+"/otlp/logs", otlpLogExport(otlpType), tokenB)
		if res.status != http.StatusOK && res.status != http.StatusAccepted {
			t.Fatalf("OTLP log export: %s", res)
		}
		if rejected := num(jsonBody(t, res), "partialSuccess.rejectedLogRecords"); rejected != 0 {
			t.Fatalf("OTLP export rejected %v records: %s", rejected, res)
		}
		eventually(t, "OTLP exception grouped", time.Minute, 3*time.Second, func() (bool, string) {
			doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
			for _, it := range issueObjects(field(doc, "items")) {
				if strings.HasPrefix(str(it, "title"), otlpType) {
					return true, ""
				}
			}
			return false, compact(field(doc, "items"))
		})
	})
	s.check("http_5xx_grouped", func(t *testing.T) {
		const hits = 3
		for i := range hits {
			if r := get(tg.appURL(slug) + "/status?code=500&n=" + strconv.Itoa(i)); r.status != http.StatusInternalServerError {
				t.Fatalf("GET /status?code=500: %s", r)
			}
		}
		// HTTP issues group by status and class (ADR-20261207120000): the
		// title names the status, the route is in the issue's route list.
		// Releases before that grouping put the route in the title.
		eventually(t, "gateway 5xx grouped into an HTTP issue", 3*time.Minute, 5*time.Second, func() (bool, string) {
			doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
			var titles []string
			for _, it := range issueObjects(field(doc, "items")) {
				title := str(it, "title")
				titles = append(titles, fmt.Sprintf("%s ×%v", title, num(it, "event_count")))
				if !strings.HasPrefix(title, "HTTP 500") || num(it, "event_count") < hits {
					continue
				}
				if strings.Contains(title, "/status") || issueHasRoute(issueDetail(t, tg, slug, str(it, "id")), "/status") {
					return true, ""
				}
			}
			return false, strings.Join(titles, "; ")
		})
	})
	s.check("release_comparison", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "releases", "compare", "--app", slug,
			"--baseline", depA, "--candidate", depB).stdout)
		if str(doc, "baseline.deployment_id") != depA || str(doc, "candidate.deployment_id") != depB {
			t.Fatalf("release comparison: %s", compact(doc))
		}
	})
	s.check("frequency_and_compound_alerts", func(t *testing.T) {
		skipHidden(t, hidden, "issue-alert-policies")
		const alertType = "E2EJourneyAlertError"
		// An app takes one webhook per target URL and webhook_subscribed
		// already holds /cron; the query string makes this one distinct.
		hook := object(t, tg.ok(t, time.Minute, "webhook", "create", "--app", slug,
			"--target-url", tg.appURL(slug)+"/cron?hook=alerts", "--retry-policy", "none",
			"--event", "issue.frequency_threshold_reached", "--event", "issue.compound_threshold_reached").stdout)
		hookID := str(hook, "id")
		if hookID == "" {
			t.Fatalf("webhook create printed no id: %s", compact(hook))
		}
		if secret := str(hook, "webhook_secret"); secret != "" {
			tg.addSensitive(secret)
		}
		dir := t.TempDir()
		writeFile(t, dir, "frequency.json", `{"rules":[{"key":"e2ej-burst","enabled":true,"minimum_events":2,"window_seconds":300,"cooldown_seconds":60}]}`)
		freq := object(t, tg.ok(t, time.Minute, "debug", "issue", "frequency", "set", "--app", slug,
			"--rules-file", filepath.Join(dir, "frequency.json")).stdout)
		if len(issueObjects(field(freq, "rules"))) != 1 {
			t.Fatalf("frequency set: %s", compact(freq))
		}
		// minimum_customers 0 makes the compound rule event-only: the journey
		// has no verified customers (docs/issues.md#customer-impact).
		compound := object(t, tg.ok(t, time.Minute, "debug", "issue", "compound-alert", "set", "--app", slug,
			"--key", "e2ej-compound", "--minimum-events", "2", "--minimum-customers", "0",
			"--window-seconds", "300", "--cooldown-seconds", "60", "--expected-revision", "0").stdout)
		if len(issueObjects(field(compound, "rules"))) != 1 {
			t.Fatalf("compound-alert set: %s", compact(compound))
		}
		for line := range 2 {
			issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEventOf(t, alertType, "/alerts", 30+line), tokenB))
		}
		want := []string{"issue.frequency_threshold_reached", "issue.compound_threshold_reached"}
		eventually(t, "threshold alert webhooks delivered", 3*time.Minute, 5*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "webhook", "deliveries", "--app", slug, hookID, "--all")
			if res.exit != 0 {
				return false, res.problem()
			}
			delivered := map[string]string{}
			for _, d := range issueObjects(field(object(t, res.stdout), "deliveries")) {
				if delivered[str(d, "event")] != "succeeded" {
					delivered[str(d, "event")] = str(d, "status")
				}
			}
			for _, ev := range want {
				if delivered[ev] != "succeeded" {
					return false, fmt.Sprint(delivered)
				}
			}
			return true, ""
		})
	})
	s.check("ownership_rule_assigns_team", func(t *testing.T) {
		skipHidden(t, hidden, "issue-ownership")
		const ownedType = "E2EJourneyOwnedError"
		me := str(object(t, tg.ok(t, time.Minute, "whoami").stdout), "id")
		team := object(t, tg.ok(t, time.Minute, "debug", "issue", "teams", "save", "--app", slug,
			"--key", "e2ej-team", "--name", "Journey team", "--members", me).stdout)
		teamID := str(team, "id")
		if teamID == "" {
			t.Fatalf("teams save: %s", compact(team))
		}
		dir := t.TempDir()
		writeFile(t, dir, "rules.json", fmt.Sprintf(`{"rules":[{"exception_type":%q,"assignee_team_id":%q}]}`, ownedType, teamID))
		tg.ok(t, time.Minute, "debug", "issue", "ownership-rule", "set", "--app", slug, "--rules-file", filepath.Join(dir, "rules.json"))
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEventOf(t, ownedType, "/owned", 12), tokenB))
		it := findIssue(t, tg, slug, str(doc, "issue_id"))
		if str(it, "assignee_team_id") != teamID {
			t.Fatalf("a new %s issue must be assigned to team %s: %s", ownedType, teamID, compact(it))
		}
	})
	s.check("saved_view_lists_issue", func(t *testing.T) {
		skipHidden(t, hidden, "issue-saved-views")
		tg.ok(t, time.Minute, "debug", "issue", "views", "save", "--app", slug,
			"--key", "e2ej-open", "--name", "Journey open", "--state", "open")
		doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "views", "apply", "--app", slug, "--key", "e2ej-open").stdout)
		if !hasIssue(doc, issueID) {
			t.Fatalf("the open-issues view does not list open issue %s: %s", issueID, compact(field(doc, "items")))
		}
	})
	s.check("split_rule_moves_route", func(t *testing.T) {
		skipHidden(t, hidden, "issue-split-rules")
		const splitType = "E2EJourneySplitError"
		// Grouping ignores the route, so both routes share one issue.
		var sourceID string
		for i, route := range []string{"/split/a", "/split/a", "/split/b"} {
			doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEventOf(t, splitType, route, 60+i), tokenB))
			if sourceID == "" {
				sourceID = str(doc, "issue_id")
			} else if str(doc, "issue_id") != sourceID {
				t.Fatalf("%s on %s opened %s, want %s", splitType, route, str(doc, "issue_id"), sourceID)
			}
		}
		key := tg.scopedKey(t, "issues-split", "deploy:write", "apps:read")
		base := "/v1/apps/" + slug + "/issues/" + sourceID
		matcher := map[string]any{"route": "/split/b"}
		preview := tg.apiCall(http.MethodPost, base+"/split-preview", matcher, key)
		if preview.status != http.StatusOK || num(jsonBody(t, preview), "matching_event_count") != 1 {
			t.Fatalf("split preview for /split/b: %s", preview)
		}
		created := tg.apiCall(http.MethodPost, base+"/split-rules", matcher, key)
		if created.status != http.StatusOK {
			t.Fatalf("split rule: %s", created)
		}
		rule := jsonBody(t, created)
		branchID := str(rule, "target_issue_id")
		if branchID == "" || branchID == sourceID || num(rule, "initial_moved_event_count") != 1 {
			t.Fatalf("split rule must move the one /split/b occurrence into a new issue: %s", compact(rule))
		}
		doc := issueIngestOK(t, tg.apiCall(http.MethodPost, ingestPath, issueEventOf(t, splitType, "/split/b", 70), tokenB))
		if str(doc, "issue_id") != branchID {
			t.Fatalf("a new /split/b occurrence went to %s, want the split branch %s", str(doc, "issue_id"), branchID)
		}
	})
	s.check("revoked_token_refused", func(t *testing.T) {
		tg.ok(t, time.Minute, "debug", "issue", "token", "revoke", tokenAID, "--app", slug)
		res := tg.apiCall(http.MethodPost, ingestPath, issueEvent(t, "after revoke", 41), tokenA)
		if res.status != http.StatusUnauthorized && res.status != http.StatusForbidden {
			t.Fatalf("a revoked ingest token must be refused: %s", res)
		}
	})
}

// issueToken mints a deployment-bound ingest token; owner revokes it.
func issueToken(t, owner *testing.T, tg *target, slug, deployment, name string) (token, id string) {
	t.Helper()
	doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "token", "create", "--app", slug,
		"--release", deployment, "--name", "e2ej-"+name, "--expires-in", "2h").stdout)
	token, id = str(doc, "token"), str(doc, "id")
	if !strings.HasPrefix(token, "g_issue_") || id == "" || str(doc, "deployment_id") != deployment {
		t.Fatalf("token create: id %q deployment %q token prefix ok=%v", id, str(doc, "deployment_id"), strings.HasPrefix(token, "g_issue_"))
	}
	tg.addSensitive(token)
	owner.Cleanup(func() { tg.run(owner, time.Minute, "debug", "issue", "token", "revoke", id, "--app", slug) })
	return token, id
}

// issueEvent is one occurrence of the journey's failure, as an SDK sends it.
func issueEvent(t *testing.T, message string, line int) map[string]any {
	t.Helper()
	return map[string]any{
		"event_id":       newUUID(t),
		"occurred_at":    time.Now().UTC().Format(time.RFC3339Nano),
		"exception_type": issuesExceptionType,
		"message":        message,
		"source_kind":    "exception",
		"route":          "/exports",
		"frames": []map[string]any{
			{"file": "src/exports/format.js", "function": "formatExportDate", "line": line, "in_app": true},
			{"file": "src/exports/handler.js", "function": "generateExport", "line": 18, "in_app": true},
		},
	}
}

// issueEventOf is one occurrence of another failure type on route.
func issueEventOf(t *testing.T, exceptionType, route string, line int) map[string]any {
	t.Helper()
	ev := issueEvent(t, exceptionType+" in the journey", line)
	ev["exception_type"] = exceptionType
	ev["route"] = route
	return ev
}

// issueHasRoute reports whether an issue detail's route breakdown lists route.
// HTTP issues record the gateway's "METHOD /path" route; SDK events carry
// the route as reported.
func issueHasRoute(detail map[string]any, route string) bool {
	for _, r := range issueObjects(field(detail, "routes")) {
		if got := str(r, "route"); got == route || strings.HasSuffix(got, " "+route) {
			return true
		}
	}
	return false
}

// issueIngestOK decodes a 202 from the ingest endpoint.
func issueIngestOK(t *testing.T, res httpResult) map[string]any {
	t.Helper()
	if res.status != http.StatusAccepted {
		t.Fatalf("issue ingest: %s", res)
	}
	return jsonBody(t, res)
}

func otlpLogExport(exceptionType string) map[string]any {
	attr := func(k, v string) map[string]any {
		return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
	}
	return map[string]any{"resourceLogs": []any{map[string]any{
		"resource": map[string]any{"attributes": []any{attr("service.name", "e2ej-issues")}},
		"scopeLogs": []any{map[string]any{"logRecords": []any{map[string]any{
			"timeUnixNano": strconv.FormatInt(time.Now().UnixNano(), 10),
			"severityText": "ERROR",
			"body":         map[string]any{"stringValue": "export worker failed"},
			"attributes": []any{
				attr("exception.type", exceptionType),
				attr("exception.message", "queue payload had no export id"),
				attr("exception.stacktrace", exceptionType+": queue payload had no export id\n    at readExport (src/worker/read.js:9:3)\n    at runWorker (src/worker/index.js:22:5)"),
			},
		}}}},
	}}}
}

func findIssue(t *testing.T, tg *target, slug, id string) map[string]any {
	t.Helper()
	doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
	for _, it := range issueObjects(field(doc, "items")) {
		if str(it, "id") == id {
			return it
		}
	}
	return nil
}

func hasIssue(list map[string]any, id string) bool {
	for _, it := range issueObjects(field(list, "items")) {
		if str(it, "id") == id {
			return true
		}
	}
	return false
}

func issueDetail(t *testing.T, tg *target, slug, id string) map[string]any {
	t.Helper()
	return object(t, tg.ok(t, time.Minute, "debug", "issue", "get", id, "--app", slug).stdout)
}

// asList returns the objects of a decoded JSON array.
func issueObjects(v any) []map[string]any {
	items, _ := v.([]any)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// newUUID is a random version-4 UUID.
func newUUID(t *testing.T) string {
	t.Helper()
	h := []byte(randomHex(t, 32))
	h[12] = '4'
	h[16] = "89ab"[strings.IndexByte("0123456789abcdef", h[16])%4]
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}
