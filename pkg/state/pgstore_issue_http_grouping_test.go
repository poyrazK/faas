package state_test

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

// Issues prod hunt r118/r119: one failing handler opened an HTTP issue per
// method and path, and a gateway 5xx for a request the app had already
// reported as an exception opened a second, causeless "HTTP 500" issue.
// Gateway 5xx records now group by status and class, list their routes, and
// join the app's exception for the same request.
func TestPgHTTPIssuesGroupByStatusAndJoinTheAppsException(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	dep := seedPgDeployment(t, s, ctx, app)
	now := time.Now().UTC().Truncate(time.Microsecond)
	credential := state.IssueCredential{AccountID: account.ID, AppID: app.ID, DeploymentID: dep.ID, Environment: "application"}
	record := func(event api.IssueEvent) api.IssueEventResponse {
		t.Helper()
		event.EventID, event.OccurredAt = uuid.NewString(), now
		normalized, fp, title, err := issues.Normalize(event, now, api.PlanPro.IssueLimits())
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.RecordIssue(ctx, state.RecordIssueParams{Credential: credential, Event: normalized, Fingerprint: fp, Title: title,
			PayloadHash: issues.PayloadDigest(event), GroupingVersion: issues.GroupingVersionFor(normalized), Limits: api.PlanPro.IssueLimits(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	http := func(route string, status int, class, request string) api.IssueEvent {
		return api.IssueEvent{SourceKind: "http", GroupingStrategy: issues.HTTPStatusStrategy, ExceptionType: class,
			Message: route, Route: route, HTTPStatus: status, RequestID: request}
	}

	first := record(http("GET /status", 500, "unhandled", uuid.NewString()))
	for _, route := range []string{"POST /status", "HEAD /status", "GET /status", "GET /"} {
		if got := record(http(route, 500, "unhandled", uuid.NewString())); got.IssueID != first.IssueID || got.AttachedToException {
			t.Fatalf("%s: %+v, want one HTTP issue %s", route, got, first.IssueID)
		}
	}
	if upstream := record(http("GET /status", 502, api.IssueUpstreamErrorClass, uuid.NewString())); upstream.IssueID == first.IssueID {
		t.Fatal("an upstream 502 joined the unhandled 500 issue")
	}
	detail, err := s.GetIssueDetail(ctx, app.ID, first.IssueID, now.Add(-time.Minute), now.Add(time.Minute), state.IssueDetailCursors{})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Issue.EventCount != 5 {
		t.Fatalf("event count = %d, want 5", detail.Issue.EventCount)
	}
	want := []api.IssueRouteCount{{Route: "GET /status", Events: 2}, {Route: "GET /", Events: 1}, {Route: "HEAD /status", Events: 1}, {Route: "POST /status", Events: 1}}
	if len(detail.Routes) != len(want) {
		t.Fatalf("routes = %+v, want %+v", detail.Routes, want)
	}
	for i := range want {
		if detail.Routes[i] != want[i] {
			t.Fatalf("routes = %+v, want %+v", detail.Routes, want)
		}
	}

	// The app reported the exception behind request R; the gateway's 500 for
	// R joins that issue and opens nothing.
	request := uuid.NewString()
	exception := record(api.IssueEvent{SourceKind: "exception", ExceptionType: "TypeError", Message: "cart is undefined", RequestID: request})
	attached := record(http("POST /checkout", 500, "unhandled", request))
	if !attached.AttachedToException || attached.IssueID != exception.IssueID {
		t.Fatalf("gateway 500 for a reported request: %+v, want it attached to %s", attached, exception.IssueID)
	}
	var httpIssues int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue_events WHERE app_id=$1 AND payload->>'request_id'=$2 AND payload->>'source_kind'='http'`, app.ID, request).Scan(&httpIssues); err != nil {
		t.Fatal(err)
	}
	if httpIssues != 0 {
		t.Fatalf("stored %d HTTP occurrences for a request the app reported", httpIssues)
	}
	exceptionDetail, err := s.GetIssueDetail(ctx, app.ID, exception.IssueID, now.Add(-time.Minute), now.Add(time.Minute), state.IssueDetailCursors{})
	if err != nil {
		t.Fatal(err)
	}
	if exceptionDetail.Issue.EventCount != 1 {
		t.Fatalf("exception issue counted %d events; the gateway record must not double count", exceptionDetail.Issue.EventCount)
	}
	// Only that exact request ID attaches.
	if got := record(http("POST /checkout", 500, "unhandled", strings.ToUpper(request))); got.AttachedToException {
		t.Fatal("a different request ID attached")
	}
}
