//go:build !no_pg

// adr: 20261230093736
package apidserver_test

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/issuebrowser"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

const browserIngestPath = "/v1/issue-events/browser"

func browserError(message string) api.IssueBrowserEvent {
	return api.IssueBrowserEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: "TypeError", Message: message,
		StackTrace: "TypeError: x\n    at Ue (https://shop.example/assets/index-BsK2a9f1.js:1:4821)", Page: "/cart?coupon=SECRET"}
}

func TestIssueBrowserErrors(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app, other := apidserver.SeedPGApp(t, e, "browser-shop"), apidserver.SeedPGApp(t, e, "browser-other")
	base := "/v1/apps/" + app.Slug
	for name, bad := range map[string]api.CreateIssueBrowserKeyRequest{
		"no origins":  {Name: "web"},
		"plain http":  {Name: "web", AllowedOrigins: []string{"http://shop.example"}},
		"path":        {Name: "web", AllowedOrigins: []string{"https://shop.example/a"}},
		"no name":     {AllowedOrigins: []string{"https://shop.example"}},
		"environment": {Name: "web", Environment: "Bad Name", AllowedOrigins: []string{"https://shop.example"}},
	} {
		if w := e.Do(t, "POST", base+"/issue-browser-keys", bad, nil); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	key := apidserver.IssueDecode[api.IssueBrowserKey](t, e.Do(t, "POST", base+"/issue-browser-keys",
		api.CreateIssueBrowserKeyRequest{Name: "web", Environment: "production", AllowedOrigins: []string{"https://Shop.example:443/", "https://bücher.example"}}, nil), http.StatusCreated)
	if !strings.HasPrefix(key.Key, api.IssueBrowserKeyPrefix) || key.Environment != "application" || strings.Join(key.AllowedOrigins, " ") != "https://shop.example https://xn--bcher-kva.example" {
		t.Fatalf("key = %+v", key)
	}
	send := func(want int, origin string, events ...api.IssueBrowserEvent) api.IssueBrowserEventsResponse {
		t.Helper()
		w := e.Do(t, "POST", browserIngestPath, api.IngestIssueBrowserEventsRequest{Events: events}, map[string]string{"Authorization": "Bearer " + key.Key, "Origin": origin})
		if want != http.StatusOK {
			if w.Code != want {
				t.Fatalf("send = %d, want %d: %s", w.Code, want, w.Body)
			}
			return api.IssueBrowserEventsResponse{}
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != origin {
			t.Fatalf("allowed origin = %q", got)
		}
		return apidserver.IssueDecode[api.IssueBrowserEventsResponse](t, w, want)
	}
	const site = "https://shop.example"
	send(http.StatusConflict, site, browserError("before any deployment"))
	live := apidserver.IssueSeedDeployment(t, e, app, 1)
	// A release staged in the other production scope has served nobody.
	dark := apidserver.IssueSeedDeployment(t, e, app, 9)
	foreign := apidserver.IssueSeedDeployment(t, e, other, 2)
	if _, err := (*e.Pool()).Exec(t.Context(), "UPDATE deployments SET status='live', traffic_percent=100 WHERE id=$1", live.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Pool()).Exec(t.Context(), "UPDATE deployments SET status='live', traffic_percent=0 WHERE id=$1", dark.ID); err != nil {
		t.Fatal(err)
	}
	send(http.StatusForbidden, "https://evil.example", browserError("x"))
	send(http.StatusForbidden, "", browserError("x"))
	send(http.StatusBadRequest, site)

	first, extension, wrong := browserError("total is undefined"), browserError("x"), browserError("x")
	extension.StackTrace = "    at f (chrome-extension://abc/c.js:1:2)"
	wrong.DeploymentID = foreign.ID
	if got := send(http.StatusOK, site, first, extension, wrong); got.Accepted != 1 || got.Dropped != (api.IssueBrowserEventsDropped{Invalid: 1, Filtered: 1}) {
		t.Fatalf("outcome = %+v", got)
	}
	if got := send(http.StatusOK, site, first); got.Accepted != 1 {
		t.Fatalf("retry = %+v", got)
	}

	// A retry after another release went live is still the same event.
	next := apidserver.IssueSeedDeployment(t, e, app, 3)
	if _, err := (*e.Pool()).Exec(t.Context(), "UPDATE deployments SET status='superseded', traffic_percent=0 WHERE app_id=$1 AND status='live'", app.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := (*e.Pool()).Exec(t.Context(), "UPDATE deployments SET status='live', traffic_percent=100 WHERE id=$1", next.ID); err != nil {
		t.Fatal(err)
	}
	if got := send(http.StatusOK, site, first); got.Accepted != 1 {
		t.Fatalf("retry across a release = %+v", got)
	}

	// The same failure from the server is another issue.
	token := apidserver.IssueCreateToken(t, e, app.Slug, live)
	server := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: time.Now().UTC(), ExceptionType: first.ExceptionType, Message: first.Message, StackTrace: first.StackTrace}
	fromServer := apidserver.IssueDecode[api.IssueEventResponse](t, apidserver.IssueSend(t, e, app.Slug, token, server), http.StatusAccepted)
	list := apidserver.IssueDecode[api.ListIssuesResponse](t, e.Do(t, "GET", base+"/issues", nil, nil), http.StatusOK)
	if len(list.Items) != 2 {
		t.Fatalf("issues = %+v", list.Items)
	}
	var browser api.Issue
	for _, i := range list.Items {
		if i.ID != fromServer.IssueID {
			browser = i
		}
	}
	detail := apidserver.IssueDecode[api.IssueDetail](t, e.Do(t, "GET", base+"/issues/"+browser.ID, nil, nil), http.StatusOK)
	if len(detail.Events) != 1 {
		t.Fatalf("a retried event was stored twice: %d", len(detail.Events))
	}
	if ev := detail.Events[0]; ev.SourceKind != "browser" || ev.Route != "/cart" || ev.DeploymentID != live.ID || ev.Browser == nil || browser.GroupingVersion != issues.BrowserGroupingVersion {
		t.Fatalf("occurrence = %+v", ev)
	}
	// No browser evidence reaches an agent that changes code.
	if !apidserver.IssueHasBrowserEvidence(detail) || apidserver.IssueHasBrowserEvidence(api.IssueDetail{Issue: api.Issue{GroupingVersion: 1}}) {
		t.Fatal("browser evidence is not recognized")
	}
	rules := map[string]any{"rules": []api.IssueOwnershipRule{{SourceKind: "browser", AssigneeAccountID: (*e.Acct()).ID}}}
	if w := e.Do(t, "PUT", base+"/issue-ownership-rules", rules, nil); w.Code != http.StatusOK {
		t.Fatalf("ownership rule for browser errors = %d %s", w.Code, w.Body)
	}

	// An account the capability is not released to cannot use a key it has.
	if err := (*e.S()).InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	send(http.StatusForbidden, site, browserError("not released"))
	(*e.S()).WithCapabilityGate(nil)

	keys := apidserver.IssueDecode[api.ListIssueBrowserKeysResponse](t, e.Do(t, "GET", base+"/issue-browser-keys", nil, nil), http.StatusOK)
	if len(keys.Items) != 1 || keys.Items[0].Key != key.Key || keys.Items[0].LastUsedAt == nil {
		t.Fatalf("keys = %+v", keys.Items)
	}
	if w := e.Do(t, "DELETE", "/v1/apps/"+other.Slug+"/issue-browser-keys/"+key.ID, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("another app revoked the key: %d", w.Code)
	}
	if w := e.Do(t, "DELETE", base+"/issue-browser-keys/"+key.ID, nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", w.Code, w.Body)
	}
	send(http.StatusUnauthorized, site, browserError("after revoke"))
}

// Pages open with a revoked key do not silence a valid key from their address.
func TestIssueBrowserStaleKeysDoNotBlockAnAddress(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app := apidserver.SeedPGApp(t, e, "browser-office")
	const site = "https://shop.example"
	key := apidserver.IssueDecode[api.IssueBrowserKey](t, e.Do(t, "POST", "/v1/apps/"+app.Slug+"/issue-browser-keys",
		api.CreateIssueBrowserKeyRequest{Name: "web", AllowedOrigins: []string{site}}, nil), http.StatusCreated)
	send := func(key string) int {
		return e.Do(t, "POST", browserIngestPath, api.IngestIssueBrowserEventsRequest{Events: []api.IssueBrowserEvent{browserError("x")}},
			map[string]string{"Authorization": "Bearer " + key, "Origin": site}).Code
	}
	stale := api.IssueBrowserKeyPrefix + "revoked"
	if got := send(stale); got != http.StatusUnauthorized {
		t.Fatalf("stale key = %d", got)
	}
	for range 11 {
		send(stale)
	}
	if got := send(stale); got != http.StatusTooManyRequests {
		t.Fatalf("stale key after many tries = %d", got)
	}
	// The app has no release yet, which only a request with a valid key learns.
	if got := send(key.Key); got != http.StatusConflict {
		t.Fatalf("valid key from the same address = %d", got)
	}
}

func TestIssueBrowserKeysAreLimitedPerApp(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app := apidserver.SeedPGApp(t, e, "browser-keys")
	for i := range api.IssueBrowserKeysPerApp + 1 {
		want := http.StatusCreated
		if i == api.IssueBrowserKeysPerApp {
			want = http.StatusConflict
		}
		w := e.Do(t, "POST", "/v1/apps/"+app.Slug+"/issue-browser-keys", api.CreateIssueBrowserKeyRequest{Name: fmt.Sprint("k", i), AllowedOrigins: []string{"http://localhost:3000"}}, nil)
		if w.Code != want {
			t.Fatalf("key %d = %d, want %d: %s", i, w.Code, want, w.Body)
		}
	}
}

// A page can use at most half of each limit, and never pushes out what the
// server side reported to stay within its half.
func TestIssueBrowserEventsUseHalfTheLimits(t *testing.T) {
	e := apidserver.SetupPGHandler(t, api.PlanHobby)
	app := apidserver.SeedPGApp(t, e, "browser-share")
	dep := apidserver.IssueSeedDeployment(t, e, app, 1)
	store := state.NewPgStore(*e.Pool())
	now := time.Now().UTC()
	record := func(limits api.IssueLimits, at time.Time, browser bool, message string) error {
		t.Helper()
		event, fingerprint, title, err := issues.Normalize(api.IssueEvent{EventID: uuid.NewString(), OccurredAt: at, ExceptionType: "Error", Message: message}, at, api.PlanHobby.IssueLimits())
		if browser {
			event, fingerprint, title, err = issues.NormalizeBrowser(api.IssueBrowserEvent{EventID: uuid.NewString(), OccurredAt: at, ExceptionType: "Error", Message: message}, "", at, api.PlanHobby.IssueLimits(), nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		_, err = store.RecordIssue(t.Context(), state.RecordIssueParams{Credential: state.IssueCredential{AccountID: app.AccountID, AppID: app.ID, DeploymentID: dep.ID, Environment: "application"},
			Event: event, Fingerprint: fingerprint, Title: title, PayloadHash: issues.PayloadDigest(event), GroupingVersion: issues.GroupingVersionFor(event), Limits: limits, Now: at})
		return err
	}
	counts := func() (server, browser, counted int) {
		t.Helper()
		if err := (*e.Pool()).QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE NOT browser), count(*) FILTER (WHERE browser),
			(SELECT browser_count FROM issue_event_usage WHERE app_id=$1) FROM issue_events WHERE app_id=$1`, app.ID).Scan(&server, &browser, &counted); err != nil {
			t.Fatal(err)
		}
		return server, browser, counted
	}
	limitOf := func(err error) string {
		var limit *state.IssueLimitError
		if errors.As(err, &limit) {
			return limit.Resource
		}
		return fmt.Sprint(err)
	}

	// Retained events: 6 in all, 3 for pages.
	limits := api.IssueLimits{Enabled: true, IssuesPerApp: 6, EventsPerApp: 6, EventsPerMinute: 100, RetentionDays: 7}
	old := now.Add(-time.Hour)
	for i := range 3 {
		if err := record(limits, old.Add(time.Duration(i)*time.Second), false, "server"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 8 {
		if err := record(limits, old.Add(time.Duration(10+i)*time.Second), true, "page"); err != nil {
			t.Fatal(err)
		}
	}
	if server, browser, counted := counts(); server != 3 || browser != 3 || counted != 3 {
		t.Fatalf("retained = %d server, %d browser, %d counted; want 3 of each", server, browser, counted)
	}

	// Issues: 6 in all, 3 for pages. "page" is one of them.
	for i, want := range []string{"<nil>", "<nil>", "browser_issues"} {
		if got := limitOf(record(limits, old.Add(time.Duration(30+i)*time.Second), true, "page "+strings.Repeat("a", i+1))); got != want {
			t.Fatalf("browser issue %d = %s, want %s", i+2, got, want)
		}
	}
	if err := record(limits, old.Add(40*time.Second), false, "another server failure"); err != nil {
		t.Fatalf("browser issues used up the server's: %v", err)
	}

	// Events a minute: 4 in all, 2 for pages.
	limits.EventsPerMinute = 4
	for i, want := range []string{"<nil>", "<nil>", "browser_events_per_minute"} {
		if got := limitOf(record(limits, now.Add(time.Duration(i)*time.Second), true, "page")); got != want {
			t.Fatalf("browser event %d in the minute = %s, want %s", i+1, got, want)
		}
	}
	if err := record(limits, now.Add(4*time.Second), false, "server"); err != nil {
		t.Fatalf("browser events used up the server's rate: %v", err)
	}
}

// Without the capability the key routes answer like unregistered ones. A page
// has no account to decide by before its key is read, so ingest is hidden only
// by the kill switch and TestIssueBrowserErrors covers its refusal.
func TestIssueBrowserErrorsNeedTheirCapability(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	const keys = "/v1/apps/shop/issue-browser-keys"
	for _, route := range [][2]string{{http.MethodGet, keys}, {http.MethodPost, keys}, {http.MethodDelete, keys + "/" + uuid.NewString()}} {
		assertUnregisteredRoute(t, e.do(t, route[0], route[1], nil, nil))
	}
	e.s.SeedPlatformFlag(capabilityFlag(t, issuebrowser.Capability), platformflags.Definition{Enabled: false})
	assertUnregisteredRoute(t, e.do(t, http.MethodPost, browserIngestPath, nil, nil))
}
