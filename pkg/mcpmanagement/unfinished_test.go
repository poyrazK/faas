package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261219224215 §3 — compact context lists unfinished deploy work with
// the tool and arguments that continue each item, capped at ten.
func TestCompactContextListsUnfinishedWork(t *testing.T) {
	now := time.Now().UTC()
	work := api.UnfinishedWork{Items: []api.UnfinishedItem{
		{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "op.sig", App: "git-preview-abc", Status: "pending", UpdatedAt: now, Summary: "First Git deploy: verify\x00",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionVerify, Arguments: map[string]bool{"stage_production": true, "apply": true}}},
		{Kind: api.UnfinishedKindRelease, App: "web", DeploymentID: "dep-staged", Status: "staged", UpdatedAt: now, Summary: "staged",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionPromote}},
		{Kind: api.UnfinishedKindRelease, App: "web", DeploymentID: "dep-split", Status: "split", UpdatedAt: now, Summary: "split",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionPromote}},
		{Kind: api.UnfinishedKindRelease, App: "web", DeploymentID: "dep-building", Status: "building", UpdatedAt: now, Summary: "building",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
		{Kind: "future_kind", App: "web", Status: "x", UpdatedAt: now, Summary: "new", Next: api.UnfinishedNext{Action: "later"}},
	}}
	for i := range 12 {
		work.Items = append(work.Items, api.UnfinishedItem{Kind: api.UnfinishedKindRelease, App: "web", DeploymentID: fmt.Sprintf("dep-%d", i),
			Status: "building", UpdatedAt: now, Summary: "building", Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}})
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro"})
		case "/v1/unfinished":
			_ = json.NewEncoder(w).Encode(work)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetRelease}}, "2026-07-28")
	compact := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
	items := decodeField[[]unfinishedWork](t, compact, "unfinished")
	if len(items) != contextUnfinishedLimit || string(compact["unfinished_truncated"]) != "true" {
		t.Fatalf("unfinished = %d items, truncated %s", len(items), compact["unfinished_truncated"])
	}
	preview, staged, split, building, future := items[0], items[1], items[2], items[3], items[4]
	if _, applies := preview.Next.Arguments["apply"]; applies {
		t.Fatalf("recovery must never approve: %+v", preview.Next.Arguments)
	}
	if split.Next.Tool != "gregale_get_deployment" || split.Next.Action != api.UnfinishedActionInspect || split.Next.Arguments["deployment_id"] != "dep-split" {
		t.Fatalf("split = %+v", split)
	}
	if preview.Next.Tool != continueFirstGitPreviewTool || preview.Next.Arguments["operation_id"] != "op.sig" ||
		preview.Next.Arguments["stage_production"] != true || !strings.HasPrefix(preview.Summary, "First Git deploy: verify") || strings.ContainsRune(preview.Summary, 0) {
		t.Fatalf("preview = %+v", preview)
	}
	if staged.Next.Action != api.UnfinishedActionPromote || staged.Next.Tool != "gregale_plan_promotion" || staged.Next.Arguments["app"] != "web" || staged.Next.Arguments["deployment_id"] != "dep-staged" {
		t.Fatalf("staged = %+v", staged)
	}
	if building.Next.Tool != "gregale_wait_deployment" || building.Next.Arguments["deployment_id"] != "dep-building" {
		t.Fatalf("building = %+v", building)
	}
	if future.Next.Action != api.UnfinishedActionInspect || future.Next.Tool != "" {
		t.Fatalf("an unknown kind must only be inspected: %+v", future)
	}
}

// An older server without the route leaves the context as it was.
func TestCompactContextWithoutUnfinishedRoute(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro"})
		default:
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"about:blank","title":"Not found","status":404,"code":"not_found"}`))
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken}, "2026-07-28")
	compact := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
	if compact["unfinished"] != nil || compact["unfinished_unavailable"] != nil {
		t.Fatalf("older server changed the context: %v", compact)
	}
}

// adr: 20261219224215 amendment 1 — approvals, promotions and schedules map
// to read tools; an agent approval carries only the page a person opens.
func TestCompactContextListsWaitingWork(t *testing.T) {
	now := time.Now().UTC()
	work := api.UnfinishedWork{Items: []api.UnfinishedItem{
		{Kind: api.UnfinishedKindReleaseApproval, App: "web", DeploymentID: "dep-held", Status: "waiting", UpdatedAt: now, Summary: "held",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionApprove, URL: "https://gregale.dev/dashboard/releases/dep-held/approval"}},
		{Kind: api.UnfinishedKindEnvironmentPromotion, ID: "promo-1", Project: "shop", Environment: "production", Status: "running", UpdatedAt: now, Summary: "promotion",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
		{Kind: api.UnfinishedKindAgentApproval, ID: "req-1", Status: "pending", UpdatedAt: now, Summary: "agent",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionApprove, URL: "https://gregale.dev/approve/req-1"}},
		{Kind: api.UnfinishedKindScheduledRelease, ID: "sched-1", App: "web", DeploymentID: "dep-later", Status: "scheduled", UpdatedAt: now, Summary: "scheduled",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
	}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro"})
		case "/v1/unfinished":
			_ = json.NewEncoder(w).Encode(work)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore, ToolsetRelease}}, "2026-07-28")
	compact := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
	items := decodeField[[]unfinishedWork](t, compact, "unfinished")
	if len(items) != 4 {
		t.Fatalf("unfinished = %+v", items)
	}
	held, promotion, agent, scheduled := items[0], items[1], items[2], items[3]
	if held.URL == "" || held.Next.Action != api.UnfinishedActionApprove || held.Next.Tool != "gregale_get_deployment" || held.Next.Arguments["deployment_id"] != "dep-held" {
		t.Fatalf("held = %+v", held)
	}
	if promotion.Next.Tool != "gregale_get_environment_promotion" || promotion.Next.Arguments["promotion_id"] != "promo-1" ||
		promotion.Next.Arguments["project"] != "shop" || promotion.Next.Arguments["environment"] != "production" {
		t.Fatalf("promotion = %+v", promotion)
	}
	if agent.Next.Tool != "" || agent.URL != "https://gregale.dev/approve/req-1" || agent.ID != "req-1" {
		t.Fatalf("agent = %+v", agent)
	}
	if scheduled.Next.Tool != "gregale_get_deployment" || scheduled.ID != "sched-1" {
		t.Fatalf("scheduled = %+v", scheduled)
	}
}

// A connection limited to some apps still sees its own approval request,
// which names no app, and never a project-wide promotion.
func TestCompactContextKeepsAgentApprovalForAppLimitedConnection(t *testing.T) {
	now := time.Now().UTC()
	work := api.UnfinishedWork{Items: []api.UnfinishedItem{
		{Kind: api.UnfinishedKindAgentApproval, ID: "req-1", Status: "pending", UpdatedAt: now, Summary: "agent",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait, URL: "https://gregale.dev/approve/req-1"}},
		{Kind: api.UnfinishedKindEnvironmentPromotion, ID: "promo-1", Project: "shop", Environment: "production", Status: "running", UpdatedAt: now, Summary: "promotion",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
		{Kind: api.UnfinishedKindRelease, App: "other", DeploymentID: "dep-x", Status: "building", UpdatedAt: now, Summary: "other app",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
		{Kind: api.UnfinishedKindRelease, App: "web", DeploymentID: "dep-w", Status: "building", UpdatedAt: now, Summary: "own app",
			Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
	}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro"})
		case "/v1/unfinished":
			_ = json.NewEncoder(w).Encode(work)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true,
		Toolsets: []string{ToolsetCore, ToolsetRelease}, AllowedApps: map[string]string{"web": "app-web"}}, "2026-07-28")
	compact := callTool(t, ctx, cs, "gregale_context", contextArgs{Compact: true}, false)
	items := decodeField[[]unfinishedWork](t, compact, "unfinished")
	if len(items) != 2 || items[0].Kind != api.UnfinishedKindAgentApproval || items[0].URL == "" || items[1].DeploymentID != "dep-w" {
		t.Fatalf("unfinished = %+v", items)
	}
}
