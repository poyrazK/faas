package journeys

import (
	"fmt"
	"net/http"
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
// own issue, gateway-observed HTTP 5xx become an HTTP issue, and a revoked
// token is refused.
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
		eventually(t, "gateway 5xx grouped into an HTTP issue", 3*time.Minute, 5*time.Second, func() (bool, string) {
			doc := object(t, tg.ok(t, time.Minute, "debug", "issue", "list", "--app", slug).stdout)
			var titles []string
			for _, it := range issueObjects(field(doc, "items")) {
				title := str(it, "title")
				titles = append(titles, fmt.Sprintf("%s ×%v", title, num(it, "event_count")))
				if strings.Contains(title, "500") && strings.Contains(title, "/status") && num(it, "event_count") >= hits {
					return true, ""
				}
			}
			return false, strings.Join(titles, "; ")
		})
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
