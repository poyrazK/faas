package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

func TestDeploymentHistoryLegacyAccountCursor(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "legacy-cursor")
	stamp := time.Date(2026, 11, 1, 3, 4, 5, 678901234, time.UTC)
	ids := []string{strings.Repeat("b", 32), strings.Repeat("a", 32)}
	for _, id := range ids {
		_, err := (*e.Store()).CreateDeployment(t.Context(), state.Deployment{
			AppID: app, ID: id, ImageDigest: "sha256:test", Status: state.DeployFailed, CreatedAt: stamp,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	// This adapter only implements the original state.Store interface.
	*(*e.S()).Store() = &statetest.Store{Store: *e.Store()}
	get := func(before string) api.DeploymentListResponse {
		t.Helper()
		rec := e.Do(t, http.MethodGet, "/v1/deployments?limit=1&before="+url.QueryEscape(before), nil, nil)
		var p api.DeploymentListResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
			t.Fatalf("account page: %d %s", rec.Code, rec.Body.String())
		}
		return p
	}
	first := get("")
	if len(first.Items) != 1 || first.Items[0].ID != ids[0] || first.NextBefore != stamp.Format(time.RFC3339Nano) {
		t.Fatalf("unexpected first page: %+v", first)
	}
	next, err := first.Continuation("")
	if err != nil || next == "" || next != first.NextCursor {
		t.Fatalf("missing tie-breaker: %q, %v", next, err)
	}
	if second := get(next); len(second.Items) != 1 || second.Items[0].ID != ids[1] {
		t.Fatalf("lost visible deployment: %+v", second)
	}
	if cutoff := get(first.NextBefore); len(cutoff.Items) != 0 {
		t.Fatal("explicit timestamp included tied rows")
	}
}

func TestDeploymentHistoryCursorThroughMCP(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "cursor-app")
	ctx := t.Context()
	stamp := time.Date(2026, 11, 1, 3, 4, 5, 678901234, time.UTC)
	sha := strings.Repeat("a", 40)
	var want []string
	for i := 1; i <= 5; i++ {
		id := strings.Repeat(string(rune('a'+i)), 32)
		commit := strings.Repeat("b", 40)
		if i == 1 {
			commit = sha
		}
		d, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{ID: id, AppID: app, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("c", 64), Status: state.DeployBuilding, CreatedAt: stamp, CommitSHA: commit})
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, d.ID)
	}
	slices.Sort(want)
	slices.Reverse(want)
	for _, path := range []string{"/v1/apps/cursor-app/deployments", "/v1/deployments"} {
		get := func(before string) api.DeploymentListResponse {
			t.Helper()
			rec := e.Do(t, http.MethodGet, path+"?limit=2&before="+url.QueryEscape(before), nil, nil)
			var p api.DeploymentListResponse
			if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
				t.Fatalf("%s returned %d", path, rec.Code)
			}
			return p
		}
		first := get("")
		if first.NextBefore != stamp.Format(time.RFC3339Nano) || first.NextCursor == "" || len(first.Items) != 2 {
			t.Fatalf("missing boundary on %s", path)
		}
		if old := get(first.NextBefore); len(old.Items) != 0 {
			t.Fatal("legacy timestamp must remain exclusive")
		}
		if next := get(first.NextCursor); len(next.Items) != 2 || next.Items[0].ID != want[2] {
			t.Fatal("lost tied row")
		}
		if rec := e.Do(t, http.MethodGet, path+"?before=d1.invalid", nil, nil); rec.Code != http.StatusBadRequest {
			t.Fatalf("bad cursor on %s: %d", path, rec.Code)
		}
	}

	client := deploymentHistoryClient(t, *e.H(), *e.Key())
	for _, tc := range []struct {
		label, tool string
		filter      bool
	}{
		{"app", "gregale_list_app_deployments", false},
		{"account", "gregale_list_deployments", false},
		{"commit", "gregale_list_app_deployments", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			args := map[string]any{"limit": 2}
			if tc.label != "account" {
				args["app"] = "cursor-app"
			}
			pages := 3
			if tc.filter {
				args["commit_sha"] = sha
				pages = 1 // the only match used to require all three pages
			}
			var got []string
			for i := range pages {
				res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: args})
				if err != nil || res.IsError {
					t.Fatalf("page %d: %v %v", i, err, res)
				}
				data, err := json.Marshal(res.StructuredContent)
				if err != nil {
					t.Fatal(err)
				}
				var page struct {
					Items      []struct{ ID string }
					Next       map[string]any `json:"next_arguments"`
					Pagination struct {
						More   bool   `json:"has_more"`
						Before string `json:"next_before"`
					}
				}
				if err := json.Unmarshal(data, &page); err != nil {
					t.Fatal(err)
				}
				if page.Pagination.More != (i+1 < pages) || (page.Pagination.Before != "") != (i+1 < pages) {
					t.Fatal("wrong end of history")
				}
				for _, row := range page.Items {
					got = append(got, row.ID)
				}
				if tc.filter {
					args = page.Next
				} else {
					args["before"] = page.Pagination.Before
				}
			}
			expected := want
			if tc.filter {
				expected = want[4:]
			}
			if !slices.Equal(got, expected) {
				t.Fatalf("got %v, want %v", got, expected)
			}
		})
	}
}

func deploymentHistoryClient(t *testing.T, handler http.Handler, key string) *mcp.ClientSession {
	t.Helper()
	ctx := t.Context()
	backend := httptest.NewServer(handler)
	t.Cleanup(backend.Close)
	server, err := mcpmanagement.NewServer(api.NewClient(backend.URL, key), mcpmanagement.Options{APIBase: backend.URL, Toolsets: []string{mcpmanagement.ToolsetCore, mcpmanagement.ToolsetRelease}})
	if err != nil {
		t.Fatal(err)
	}
	ct, st := mcp.NewInMemoryTransports()
	session, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	client, err := mcp.NewClient(&mcp.Implementation{Name: "history", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestDeploymentHistorySnapshotThroughMCP(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "pinned-app")
	apidserver.MustSeedApp(t, e, "other-app")
	ctx := t.Context()
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	sha := strings.Repeat("a", 40)
	insert := func(id string, stamp time.Time, commit string) string {
		d, err := (*e.Store()).CreateDeployment(ctx, state.Deployment{
			ID: strings.Repeat(id, 32), AppID: app, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64), Status: state.DeployBuilding, CreatedAt: stamp, CommitSHA: commit,
		})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	first := insert("f", at, sha)
	last := insert("b", at, sha)
	path := "/v1/apps/pinned-app/deployments"
	rec := e.Do(t, http.MethodGet, path+"?limit=1&snapshot=start", nil, nil)
	var native api.DeploymentListResponse
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &native) != nil || native.NextCursor == "" || !strings.HasPrefix(native.Snapshot, "ds1.") {
		t.Fatalf("no snapshot, HTTP %d", rec.Code)
	}
	for _, bad := range []string{path + "?snapshot=" + native.Snapshot + "x", "/v1/deployments?snapshot=" + native.Snapshot, "/v1/apps/other-app/deployments?snapshot=" + native.Snapshot, path + "?snapshot=ds1.invalid"} {
		if r := e.Do(t, http.MethodGet, bad, nil, nil); r.Code != http.StatusBadRequest {
			t.Fatalf("invalid snapshot returned %d", r.Code)
		}
	}

	client := deploymentHistoryClient(t, *e.H(), *e.Key())
	type page struct {
		Items      []struct{ ID string }
		Next       map[string]any `json:"next_arguments"`
		Pinned     bool           `json:"inserts_pinned"`
		Pagination struct {
			More   bool   `json:"has_more"`
			Before string `json:"next_before"`
		}
	}
	call := func(tool string, args map[string]any) page {
		t.Helper()
		res, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("history call failed: %v, %v", err, res)
		}
		data, err := json.Marshal(res.StructuredContent)
		var p page
		if err != nil || json.Unmarshal(data, &p) != nil || !p.Pinned {
			t.Fatal("missing insertion snapshot")
		}
		return p
	}
	const appTool = "gregale_list_app_deployments"
	const accountTool = "gregale_list_deployments"
	a := call(appTool, map[string]any{"app": "pinned-app", "limit": 1})
	b := call(accountTool, map[string]any{"limit": 1})
	c := call(appTool, map[string]any{"app": "pinned-app", "limit": 1, "commit_sha": sha})
	for _, p := range []page{a, b, c} {
		if len(p.Items) != 1 || p.Items[0].ID != first || !p.Pagination.More {
			t.Fatal("expected the newest original row")
		}
	}
	if c.Next == nil {
		t.Fatal("filtered page lost the continuation")
	}
	insert("c", at, sha)
	insert("a", at.Add(-time.Hour), sha)
	insert("d", at.Add(time.Hour), sha)
	for _, p := range []page{
		call(appTool, map[string]any{"app": "pinned-app", "before": a.Pagination.Before, "limit": 10}),
		call(accountTool, map[string]any{"before": b.Pagination.Before, "limit": 10}),
		call(appTool, c.Next),
	} {
		if len(p.Items) != 1 || p.Items[0].ID != last {
			t.Fatal("a late insert changed an in-progress walk")
		}
		if p.Next != nil || p.Pagination.More {
			t.Fatal("unexpected next page")
		}
	}
	if fresh := call(appTool, map[string]any{"app": "pinned-app", "limit": 10, "commit_sha": sha}); len(fresh.Items) != 5 || fresh.Pagination.More {
		t.Fatal("new search did not include later commits")
	}
}

func TestListAppDeploymentsCommitFilter(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "by-commit")
	other := apidserver.MustSeedApp(t, e, "different-app")
	const path = "/v1/apps/by-commit/deployments?"
	sha := strings.Repeat("a", 40)
	near := sha[:39] + "b"
	stamp := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	insert := func(owner, id, commit string) string {
		d, err := (*e.Store()).CreateDeployment(t.Context(), state.Deployment{ID: strings.Repeat(id, 32), AppID: owner, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("c", 64), Status: state.DeployBuilding, CreatedAt: stamp, CommitSHA: commit})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	insert(other, "f", sha)
	insert(app, "e", near)
	insert(app, "d", "")
	first := insert(app, "c", sha)
	insert(app, "b", sha[:7])
	last := insert(app, "a", sha)
	get := func(query string) api.DeploymentListResponse {
		t.Helper()
		rec := e.Do(t, http.MethodGet, path+query, nil, nil)
		var p api.DeploymentListResponse
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &p) != nil || p.Items == nil {
			t.Fatalf("history HTTP %d", rec.Code)
		}
		return p
	}
	base := "limit=1&commit_sha=" + sha
	p := get(base + "&snapshot=start")
	if len(p.Items) != 1 || p.Items[0].ID != first || p.NextCursor == "" || p.Snapshot == "" {
		t.Fatal("missing first matching deployment")
	}
	resume := "&before=" + url.QueryEscape(p.NextCursor) + "&snapshot=" + url.QueryEscape(p.Snapshot)
	q := get(base + resume)
	if len(q.Items) != 1 || q.Items[0].ID != last || q.Snapshot != p.Snapshot || q.NextCursor != "" || q.NextBefore != "" {
		t.Fatal("unexpected last matching deployment or redundant cursor")
	}
	if got := get("commit_sha=" + near + "&limit=1"); len(got.Items) != 1 || got.Items[0].CommitSHA != near || got.NextCursor != "" {
		t.Fatal("unique match did not terminate")
	}
	if got := get("commit_sha=" + strings.Repeat("d", 40)); len(got.Items) != 0 || got.NextCursor != "" {
		t.Fatal("unexpected match")
	}
	for _, bad := range []string{"commit_sha=", "commit_sha=" + sha[:7], "commit_sha=" + strings.ToUpper(sha), "commit_sha=" + strings.Repeat("z", 40), "commit_sha=%xx", base + "&commit_sha=" + sha, "limit=1" + resume, "commit_sha=" + near + resume} {
		r := e.Do(t, http.MethodGet, path+bad, nil, nil)
		if r.Code != http.StatusBadRequest {
			t.Fatalf("bad selection returned HTTP %d", r.Code)
		}
	}
}

func TestDeploymentHistoryFiltersThroughMCP(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "releases")
	other := apidserver.MustSeedApp(t, e, "unrelated")
	const path = "/v1/apps/releases/deployments"
	const stamp = "2026-12-16T09:00:00.123456789Z"
	const offset = "2026-12-16T12:00:00.123456789+03:00"
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	insert := func(owner, id, scope, commit string, status state.DeploymentStatus, created time.Time) string {
		t.Helper()
		d, err := (*e.Store()).CreateDeployment(t.Context(), state.Deployment{ID: strings.Repeat(id, 32), AppID: owner, Status: status, Scope: scope, CreatedAt: created, CommitSHA: commit, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("c", 64)})
		if err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	first := insert(app, "c", "production", sha, state.DeployFailed, at)
	last := insert(app, "a", "production", sha, state.DeployFailed, at)
	insert(other, "f", "production", sha, state.DeployFailed, at)
	insert(app, "e", "production", sha, state.DeployBuilding, at)
	insert(app, "d", "", sha, state.DeployFailed, at)
	insert(app, "9", "production", sha, state.DeployFailed, at.Add(time.Nanosecond))
	insert(app, "8", "production", sha, state.DeployFailed, at.Add(-time.Nanosecond))
	insert(app, "7", "production", strings.Repeat("b", 40), state.DeployFailed, at)
	q := url.Values{"commit_sha": {sha}, "status": {"failed"}, "environment": {"production"}, "since": {offset}, "until": {stamp}, "snapshot": {"start"}, "limit": {"1"}}
	get := func(query string) api.DeploymentListResponse {
		t.Helper()
		r := e.Do(t, http.MethodGet, path+"?"+query, nil, nil)
		var page api.DeploymentListResponse
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &page) != nil || !page.FiltersApplied || page.Items == nil {
			t.Fatalf("unconfirmed history page, HTTP %d", r.Code)
		}
		return page
	}
	p := get(q.Encode())
	if len(p.Items) != 1 || p.Items[0].ID != first || p.Items[0].CreatedAt != stamp || p.NextCursor == "" || p.Snapshot == "" {
		t.Fatal("wrong filtered native boundary")
	}
	q.Set("before", p.NextCursor)
	q.Set("snapshot", p.Snapshot)
	q.Set("since", stamp)
	if end := get(q.Encode()); len(end.Items) != 1 || end.Items[0].ID != last || end.NextCursor != "" || end.NextBefore != "" {
		t.Fatal("wrong final native match")
	}
	for _, name := range []string{"commit_sha", "status", "environment", "since", "until"} {
		value := q.Get(name)
		q.Del(name)
		if r := e.Do(t, http.MethodGet, path+"?"+q.Encode(), nil, nil); r.Code != 400 {
			t.Errorf("dropped %s returned %d", name, r.Code)
		}
		q.Set(name, value)
	}
	for _, bad := range []string{"status=", "status=others", "environment=%20", "environment=__all__", "since=", "until=invalid", "since=2026-12-17T00:00:00Z&until=" + stamp, "since=" + stamp + "&since=" + stamp, "until=" + stamp + "&until=" + stamp, "status=failed&status=live", "environment=default&environment=staging"} {
		if r := e.Do(t, http.MethodGet, path+"?"+bad, nil, nil); r.Code != 400 {
			t.Errorf("bad filter %s returned %d", bad, r.Code)
		}
	}
	client := deploymentHistoryClient(t, *e.H(), *e.Key())
	args := map[string]any{"app": "releases", "since": offset, "until": stamp, "status": "failed", "environment": "production", "commit_sha": sha, "limit": 1}
	for i, want := range []string{first, last} {
		res, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: "gregale_list_app_deployments", Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("call %d: %v, %v", i, err, res)
		}
		var out struct {
			Items  []api.DeploymentResponse
			Pinned bool           `json:"inserts_pinned"`
			Next   map[string]any `json:"next_arguments"`
		}
		b, err := json.Marshal(res.StructuredContent)
		if err != nil || json.Unmarshal(b, &out) != nil || !out.Pinned || len(out.Items) != 1 || out.Items[0].ID != want || out.Items[0].CreatedAt != stamp || (out.Next != nil) != (i == 0) {
			t.Fatalf("unexpected page %d: %s", i, b)
		}
		if i == 0 {
			insert(app, "b", "production", sha, state.DeployFailed, at)
			for _, name := range []string{"app", "since", "until", "status", "environment", "commit_sha"} {
				if out.Next[name] != args[name] {
					t.Errorf("continuation changed %s", name)
				}
			}
			args = out.Next
		}
	}
}
