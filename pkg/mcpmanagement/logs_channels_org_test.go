// adr: 20261119110000
package mcpmanagement

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// logsFixture serves log, drain, channel and org routes on top of the
// operation fixture.
type logsFixture struct {
	*operationFixture
	lmu            sync.Mutex
	logQueries     []string
	tests          int
	orgReads       []string
	drain          api.AppLogDrainResponse
	afterAnalytics api.AppLogDrainResponse
}

func newLogsFixture(t *testing.T, org string) (*management, *logsFixture) {
	t.Helper()
	f := &logsFixture{operationFixture: &operationFixture{base: newLocalFixture(t, true, "release-base"), revision: 1, values: map[string]string{}}}
	backend := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(backend.Close)
	_, m, err := newManagementServer(api.NewClient(backend.URL, testToken), Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, agentKey: true, Toolsets: []string{ToolsetAll}})
	if err != nil {
		t.Fatal(err)
	}
	m.opts.Org = org
	return m, f
}

func (f *logsFixture) serve(w http.ResponseWriter, r *http.Request) {
	f.lmu.Lock()
	defer f.lmu.Unlock()
	encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	appID := f.base.app.ID
	switch path := r.URL.Path; {
	case path == "/v1/apps/alpha/log-events":
		f.logQueries = append(f.logQueries, r.URL.RawQuery)
		encode(api.LogEventsResponse{})
	case path == "/v1/apps/alpha/log-drains":
		encode([]api.AppLogDrainResponse{{ID: "d-1", AppID: appID, Kind: "http", TargetURL: "https://logs.example.com/ingest?api_key=SECRET", Enabled: true}})
	case path == "/v1/apps/alpha/log-drains/d-1":
		encode(f.drain)
	case path == "/v1/apps/alpha/log-drains/d-1/health":
		encode(api.AppLogDrainHealthResponse{LogDrainID: "d-1"})
	case path == "/v1/apps/alpha/log-drains/d-1/analytics":
		f.drain = f.afterAnalytics
		encode(api.AppLogDrainAnalyticsResponse{LogDrainID: "d-1", Window: "24h"})
	case path == "/v1/apps/alpha/log-drains/d-other":
		encode(api.AppLogDrainResponse{ID: "d-other", AppID: "another-app"})
	case path == "/v1/notification-channels":
		encode([]api.NotificationChannelResponse{{ID: "ch-1", Kind: "slack", Target: "https://hooks.slack.com/services/T0/B0/SECRET", LastError: `Post "https://hooks.slack.com/services/T0/B0/SECRET": context deadline exceeded`}, {ID: "ch-2", Kind: "email", Target: "oncall@example.com"}})
	case path == "/v1/notification-channels/ch-1":
		encode(api.NotificationChannelResponse{ID: "ch-1", Kind: "slack", Target: "https://hooks.slack.com/services/T0/B0/SECRET"})
	case path == "/v1/notification-channels/ch-1/test":
		f.tests++
		encode(api.TestNotificationChannelResponse{Delivered: true})
	case path == "/v1/orgs":
		encode(api.OrgListResponse{Orgs: []api.OrgResponse{{Slug: "acme"}}})
	case path == "/v1/orgs/acme/members":
		f.orgReads = append(f.orgReads, "members")
		encode(api.MemberListResponse{Members: []api.OrgMemberResponse{{AccountID: "a-1", Role: "admin"}}})
	case path == "/v1/orgs/acme/invitations":
		f.orgReads = append(f.orgReads, "invitations")
		encode(api.InvitationListResponse{})
	default:
		f.lmu.Unlock()
		f.serveHTTP(w, r)
		f.lmu.Lock()
	}
}

func TestLogSearchBoundsFilters(t *testing.T) {
	m, f := newLogsFixture(t, "")
	if _, err := m.searchLogs(t.Context(), logSearchArgs{logFilterArgs: logFilterArgs{App: "alpha", Level: "error", Status: "5xx", Query: "timeout"}}); err != nil {
		t.Fatal(err)
	}
	if len(f.logQueries) != 1 || !strings.Contains(f.logQueries[0], "since=1h") || !strings.Contains(f.logQueries[0], "q=timeout") {
		t.Fatalf("queries = %v", f.logQueries)
	}
	for _, a := range []logSearchArgs{
		{logFilterArgs: logFilterArgs{App: "alpha", Query: "a\nb"}},
		{logFilterArgs: logFilterArgs{App: "alpha", Query: strings.Repeat("x", 257)}},
		{logFilterArgs: logFilterArgs{App: "alpha"}, Limit: 101},
		{logFilterArgs: logFilterArgs{App: "alpha"}, Cursor: "a\nb"},
	} {
		if _, err := m.searchLogs(t.Context(), a); err == nil {
			t.Errorf("accepted %+v", a)
		}
	}
}

func TestDestinationsHideCredentials(t *testing.T) {
	m, _ := newLogsFixture(t, "")
	for _, call := range []func() (any, error){
		func() (any, error) { return m.listLogDrains(t.Context(), appArgs{App: "alpha"}) },
		func() (any, error) { return m.listNotificationChannels(t.Context(), struct{}{}) },
	} {
		out, err := call()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(out)
		if strings.Contains(string(raw), "SECRET") || strings.Contains(string(raw), "oncall@") {
			t.Fatalf("destination leaked: %s", raw)
		}
	}
	if _, err := m.getLogDrainHealth(t.Context(), logDrainArgs{App: "alpha", Drain: "d-other"}); err == nil {
		t.Fatal("another app's drain accepted")
	}
}

func TestLogDrainHealthRechecksAfterAnalytics(t *testing.T) {
	m, f := newLogsFixture(t, "")
	enabled := true
	args := logDrainArgs{App: "alpha", Drain: "d-1", ExpectedEnabled: &enabled, ExpectedDestination: "https://logs.example.com"}
	for _, tc := range []struct {
		name   string
		change func(*api.AppLogDrainResponse)
	}{
		{"unchanged", nil},
		{"destination", func(d *api.AppLogDrainResponse) { d.TargetURL = "https://other.example.com/SECRET" }},
		{"same host", func(d *api.AppLogDrainResponse) { d.TargetURL = "https://logs.example.com/SECRET" }},
		{"disabled", func(d *api.AppLogDrainResponse) { d.Enabled = false }},
		{"app", func(d *api.AppLogDrainResponse) { d.AppID = "other" }},
		{"drain", func(d *api.AppLogDrainResponse) { d.ID = "other" }},
		{"revision", func(d *api.AppLogDrainResponse) { d.UpdatedAt = "2026-12-17T12:01:00Z" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.lmu.Lock()
			f.drain = api.AppLogDrainResponse{ID: "d-1", AppID: f.base.app.ID, TargetURL: "https://logs.example.com/ingest", Enabled: true, UpdatedAt: "2026-12-17T12:00:00Z"}
			f.afterAnalytics = f.drain
			if tc.change != nil {
				tc.change(&f.afterAnalytics)
			}
			f.lmu.Unlock()
			out, err := m.getLogDrainHealth(t.Context(), args)
			var e *inputError
			if tc.change == nil {
				if out == nil || err != nil {
					t.Fatalf("stable drain: %v", err)
				}
			} else if !errors.As(err, &e) || e.code != "log_drain_changed" || strings.Contains(e.message, "SECRET") || out != nil {
				t.Fatalf("expected a safe drain change error without metrics, got %v", err)
			}
		})
	}
}

func TestChannelTestIsRateLimited(t *testing.T) {
	m, f := newLogsFixture(t, "")
	if _, err := m.testNotificationChannel(t.Context(), channelArgs{Channel: "ch-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.testNotificationChannel(t.Context(), channelArgs{Channel: "ch-1"}); err == nil {
		t.Fatal("second test within a minute accepted")
	}
	if f.tests != 1 {
		t.Fatalf("tests = %d", f.tests)
	}
}

func TestOrgMembersStayInTheConnectionsOrg(t *testing.T) {
	m, f := newLogsFixture(t, "acme")
	if _, err := m.listOrgMembers(t.Context(), orgArgs{Org: "other"}); err == nil {
		t.Fatal("another organization accepted")
	}
	if _, err := m.listOrgMembers(t.Context(), orgArgs{}); err != nil {
		t.Fatal(err)
	}
	if len(f.orgReads) != 2 {
		t.Fatalf("reads = %v", f.orgReads)
	}
	m, f = newLogsFixture(t, "")
	if _, err := m.listOrgMembers(t.Context(), orgArgs{Org: "nope"}); err == nil {
		t.Fatal("organization outside membership accepted")
	}
	// A personal connection that names no organization reads the account's
	// only one; it used to be refused with "name the organization".
	if _, err := m.listOrgMembers(t.Context(), orgArgs{}); err != nil {
		t.Fatal(err)
	}
	if len(f.orgReads) != 2 {
		t.Fatalf("personal reads = %v", f.orgReads)
	}
}

// A personal connection's key cannot read a company organization
// (ADR-20261129100000 amendment 1); the agent is told why instead of getting
// apid's raw 403. Other refusals pass through.
func TestPersonalConnectionRefusedExplainsTheBoundKey(t *testing.T) {
	bound := &api.APIError{Problem: api.Problem{Status: http.StatusForbidden, Code: api.CodeOrgRoleForbidden,
		Detail: "this API key is bound to another application or organization; sign in with `gregale login`, or use a key minted in this organization"}}
	if err := personalConnectionRefused(bound, "acme"); err == nil || !strings.Contains(err.Error(), "key minted in acme") {
		t.Fatalf("bound-key refusal = %v", err)
	}
	role := &api.APIError{Problem: api.Problem{Status: http.StatusForbidden, Code: api.CodeOrgRoleForbidden, Detail: "your role does not allow x"}}
	if err := personalConnectionRefused(role, "acme"); !errors.Is(err, role) {
		t.Fatalf("role refusal = %v, want it unchanged", err)
	}
}
