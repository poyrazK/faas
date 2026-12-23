package sandboxdata_test

// adr: 20261027090013 — Session activity events through the session gateway.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func eventsGuest(q api.SandboxEventQuery) (any, error) {
	switch q.Service {
	case "old":
		return nil, &sandboxproto.GuestError{Code: sandboxproto.CodeInvalidRequest, Message: "unknown op events"}
	case "bad":
		return map[string]any{"items": []any{map[string]any{"seq": 1, "type": "private-value"}}, "next_after": 1}, nil
	}
	item := map[string]any{"seq": 5, "at_unix_ms": 1234, "type": "service.unhealthy", "handle": "c0123456789abcdef", "service": "api", "reason": "unexpected_status", "http_status": 503, "body": "private-value"}
	return map[string]any{"items": []any{item}, "next_after": 7, "env": "private-value"}, nil
}

func TestSandboxEventsGateway(t *testing.T) {
	f := newFixture(t)
	token := f.token(t, placed())
	const route = "/v1/sandboxes/sbx-1/events"
	if !api.IsSandboxDataPath(route) || f.do(t, http.MethodGet, route, "", nil).Code != 404 {
		t.Fatal("expected a session-gated route")
	}
	for _, bad := range []string{"?after=-1", "?after=1&after=2", "?after=x", "?limit=0", "?limit=65", "?wait_ms=30001", "?wait_ms=-1", "?service=BAD", "?handle=x", "?type=unknown", "?service=", "?extra=1"} {
		if rec := f.do(t, http.MethodGet, route+bad, token, nil); rec.Code != 400 {
			t.Errorf("%s: %d %s", bad, rec.Code, rec.Body)
		}
	}
	if len(f.vmmd.requests()) != 0 {
		t.Fatal("bad query reached guest")
	}
	q := api.SandboxEventQuery{After: 3, Service: "api", Handle: "c0123456789abcdef", Type: api.EventServiceUnhealthy, Limit: 2, WaitMillis: 500}
	rec := f.do(t, http.MethodGet, route+"?"+q.Values().Encode(), token, nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "private-value") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := f.vmmd.requests()[0]; got.Op != sandboxproto.OpEvents || got.Events == nil || *got.Events != q {
		t.Fatal(got)
	}
	for query, want := range map[string]int{"?service=bad": 502, "?service=old": 422, "?after=5": 502, "?type=command.started": 502} {
		if rec := f.do(t, http.MethodGet, route+query, token, nil); rec.Code != want {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body)
		}
	}
	srv := httptest.NewServer(f.mux)
	defer srv.Close()
	client := api.NewClient(srv.URL, "account")
	page, err := client.ListSandboxEvents(t.Context(), "sbx-1", token, q)
	if err != nil || len(page.Items) != 1 || page.NextAfter != 7 || page.Items[0].HTTPStatus != 503 {
		t.Fatal(page, err)
	}
}
