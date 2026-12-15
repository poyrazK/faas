package issues

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// One failing handler or backend is one HTTP issue (prod hunt r118): with
// http-status-v1 the route, method and path stay evidence on each event but
// do not split the group. Status and error class still do.
func TestHTTPStatusGroupingSpansRoutesAndMethods(t *testing.T) {
	now := time.Now().UTC()
	http := func(route string, status int, class string) api.IssueEvent {
		return api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, SourceKind: "http", GroupingStrategy: HTTPStatusStrategy,
			ExceptionType: class, Message: route, Route: route, HTTPStatus: status, RequestID: uuid.NewString()}
	}
	fingerprint := func(in api.IssueEvent) (string, string) {
		t.Helper()
		out, fp, title, err := Normalize(in, now, api.PlanPro.IssueLimits())
		if err != nil {
			t.Fatalf("Normalize(%s %d %s): %v", in.Route, in.HTTPStatus, in.ExceptionType, err)
		}
		if got := GroupingVersionFor(out); got != HTTPStatusGroupingVersion {
			t.Fatalf("grouping version = %d, want %d", got, HTTPStatusGroupingVersion)
		}
		return fp, title
	}
	base, title := fingerprint(http("GET /status", 500, "unhandled"))
	if title != "HTTP 500 Internal Server Error from the app" {
		t.Fatalf("title = %q", title)
	}
	for _, route := range []string{"POST /status", "HEAD /status", "GET /", "GET /index.html", "GET /api/{id}"} {
		if fp, _ := fingerprint(http(route, 500, "unhandled")); fp != base {
			t.Fatalf("%s opened its own issue; one status and class is one issue", route)
		}
	}
	upstream, upstreamTitle := fingerprint(http("GET /status", 502, api.IssueUpstreamErrorClass))
	if upstream == base {
		t.Fatal("an upstream 502 grouped with an unhandled 500")
	}
	if upstreamTitle != "HTTP 502 Bad Gateway from the app (a service it calls failed)" {
		t.Fatalf("upstream title = %q", upstreamTitle)
	}
	if other, _ := fingerprint(http("GET /status", 504, api.IssueUpstreamErrorClass)); other == upstream {
		t.Fatal("a 504 grouped with a 502")
	}

	// The saved explanation reproduces the fingerprint, so issue detail can
	// say why occurrences grouped.
	in := http("GET /", 500, "unhandled")
	_, fp, _, _ := Normalize(in, now, api.PlanPro.IssueLimits())
	explanation := ExplainGrouping(in, HTTPStatusGroupingVersion, fp)
	if explanation == nil || explanation.Strategy != HTTPStatusStrategy || explanation.Basis != "http-status" || explanation.DiscriminatorValue != "500" {
		t.Fatalf("explanation = %+v", explanation)
	}
}

// http-status-v1 is only for HTTP 5xx occurrences: an exception or a 4xx
// cannot opt into a grouping that ignores its frames and message.
func TestHTTPStatusGroupingRejectsOtherEvents(t *testing.T) {
	now := time.Now().UTC()
	for name, in := range map[string]api.IssueEvent{
		"exception":  {ExceptionType: "TypeError", Message: "x", SourceKind: "exception"},
		"client 4xx": {ExceptionType: "client_error", Route: "/", HTTPStatus: 404, SourceKind: "http"},
		"no status":  {ExceptionType: "unhandled", Route: "/", SourceKind: "http"},
	} {
		in.EventID, in.OccurredAt, in.GroupingStrategy = uuid.NewString(), now, HTTPStatusStrategy
		if _, _, _, err := Normalize(in, now, api.PlanPro.IssueLimits()); err == nil {
			t.Fatalf("%s: http-status-v1 accepted", name)
		}
	}
}
