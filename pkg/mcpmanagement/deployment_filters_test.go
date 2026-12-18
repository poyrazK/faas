package mcpmanagement

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDeploymentHistorySelection(t *testing.T) {
	var reads atomic.Int32
	const stamp = "2026-12-16T09:00:00.123456Z"
	const offset = "2026-12-16T12:00:00.123456+03:00"
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t.Fatal(err)
	}
	first, last := strings.Repeat("b", 32), strings.Repeat("a", 32)
	key := api.DeploymentCursor(at, first)
	token := "ds1." + strings.Repeat("e", 40)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := json.NewEncoder(w)
		switch r.URL.Path {
		case "/v1/apps/alpha":
			_ = out.Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
		case "/v1/apps/alpha/deployments":
			i := reads.Add(1)
			q := r.URL.Query()
			if q.Has("commit_sha") || q.Get("environment") != "default" || q.Get("status") != "failed" || q.Get("since") != stamp || q.Get("until") != stamp || q.Get("limit") != "1" {
				t.Error("wrong filters")
			}
			item := api.DeploymentResponse{ID: first, AppID: "app-one", Status: "failed", CreatedAt: stamp}
			page := api.DeploymentListResponse{FiltersApplied: true, Snapshot: token}
			switch i {
			case 1:
				if q.Has("before") || q.Get("snapshot") != "start" {
					t.Error("bad first page")
				}
				page.NextCursor = key
				page.NextBefore = stamp
			case 2:
				if q.Get("before") != key || q.Get("snapshot") != token {
					t.Error("wrong continuation")
				}
				item.ID = last
			default:
				t.Error("extra history read")
			}
			page.Items = []api.DeploymentResponse{item}
			_ = out.Encode(page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	a := workflowAgent(t, backend, catalogOptions(t, backend.URL, []string{ToolsetCore}, true))
	args := map[string]any{"app": "alpha", "environment": "default", "status": "failed", "since": offset, "until": stamp, "limit": 1}
	page := a.call(historyPageTool, args, false)
	next := decodeField[map[string]any](t, page, "next_arguments")
	if got := decodeField[[]deploymentView](t, page, "items"); len(got) != 1 || got[0].ID != first || next["since"] != offset || next["commit_sha"] != nil {
		t.Fatal("wrong first match or continuation")
	}
	for name, value := range map[string]any{"status": "live", "environment": "stage", "since": "2026-12-15T00:00:00Z", "until": "2026-12-17T00:00:00Z", "commit_sha": historyCommit, "limit": 2} {
		changed := maps.Clone(next)
		changed[name] = value
		if code := decodeField[string](t, a.call(historyPageTool, changed, true), "code"); code != "invalid_argument" {
			t.Errorf("changed %s: %s", name, code)
		}
	}
	for _, name := range []string{"status", "environment", "since", "until"} {
		changed := maps.Clone(next)
		delete(changed, name)
		a.call(historyPageTool, changed, true)
		a.call(historyPageTool, map[string]any{"app": "alpha", name: ""}, true)
	}
	for name, value := range map[string]string{"status": "Failed", "environment": "__all__", "since": "2026-12-17T00:00:00Z", "until": "today"} {
		bad := maps.Clone(args)
		bad[name] = value
		a.call(historyPageTool, bad, true)
	}
	if reads.Load() != 1 {
		t.Fatal("invalid selections reached history")
	}
	page = a.call(historyPageTool, next, false)
	if got := decodeField[[]deploymentView](t, page, "items"); len(got) != 1 || got[0].ID != last || page["next_arguments"] != nil || reads.Load() != 2 {
		t.Fatal("bad terminal page")
	}
}

func TestDeploymentHistoryFilterGuards(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"authorized", ""}, {"denied", "environment_access_denied"}, {"recreated", "environment_access_denied"},
		{"empty_recreated", "environment_access_denied"}, {"legacy", "native_upgrade_required"},
		{"scope", "invalid_response"}, {"status", "invalid_response"}, {"time", "invalid_response"},
		{"missing_time", "invalid_response"}, {"commit", "invalid_response"}, {"app", "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			const hidden = "never-disclose-this-deployment"
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				out := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/alpha":
					_ = out.Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
				case "/v1/projects/site":
					_ = out.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: "project-one", Slug: "site"}, Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}})
				case "/v1/projects/site/environments/production":
					id := "env-one"
					if strings.HasSuffix(tc.name, "recreated") && reads.Load() > 0 {
						id = "env-two"
					}
					_ = out.Encode(api.ProjectEnvironmentResponse{ID: id, ProjectID: "project-one", Slug: "production"})
				case "/v1/apps/alpha/deployments":
					reads.Add(1)
					if r.URL.Query().Get("environment") != "production" {
						t.Error("lost environment")
					}
					d := api.DeploymentResponse{ID: hidden, AppID: "app-one", Scope: "production", Status: "failed", CreatedAt: "2026-12-16T09:00:00Z", CommitSHA: historyCommit}
					switch tc.name {
					case "app":
						d.AppID = "app-two"
					case "scope":
						d.Scope = "default"
					case "status":
						d.Status = "live"
					case "time":
						d.CreatedAt = "2026-12-16T08:59:59.999999999Z"
					case "missing_time":
						d.CreatedAt = ""
					case "commit":
						d.CommitSHA = ""
					}
					p := api.DeploymentListResponse{FiltersApplied: tc.name != "legacy", Items: []api.DeploymentResponse{d}}
					if tc.name == "empty_recreated" || tc.name == "legacy" {
						p.Items = []api.DeploymentResponse{}
					}
					_ = out.Encode(p)
				default:
					http.NotFound(w, r)
				}
			}))
			defer backend.Close()
			opts := catalogOptions(t, backend.URL, []string{ToolsetCore}, true)
			opts.AllowedApps = map[string]string{"alpha": "app-one"}
			if tc.name != "denied" {
				opts.Environments.Named["site/production"] = EnvironmentGrant{Project: "site", ProjectID: "project-one", Environment: "production", EnvironmentID: "env-one", Apps: opts.AllowedApps}
			}
			a := workflowAgent(t, backend, opts)
			args := map[string]any{"app": "alpha", "environment": "production", "since": "2026-12-16T09:00:00Z", "status": "failed", "commit_sha": historyCommit}
			page := a.call(historyPageTool, args, tc.code != "")
			if tc.code == "" {
				if rows := decodeField[[]deploymentView](t, page, "items"); len(rows) != 1 || rows[0].Scope != "production" {
					t.Fatal("missing permitted deployment")
				}
			} else if code := decodeField[string](t, page, "code"); code != tc.code || strings.Contains(string(mustJSON(t, page)), hidden) || page["items"] != nil || page["next_arguments"] != nil {
				t.Fatalf("unsafe error or wrong code: %s", code)
			}
			want := int32(1)
			if tc.name == "denied" {
				want = 0
			}
			if reads.Load() != want {
				t.Fatalf("got %d history reads, want %d", reads.Load(), want)
			}
		})
	}
}

func TestDeploymentHistoryMixedScopeGuards(t *testing.T) {
	for _, mode := range []string{"many", "recreated", "lookahead_recreated"} {
		t.Run(mode, func(t *testing.T) {
			var environmentReads, projectReads, appReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				enc := json.NewEncoder(w)
				switch r.URL.Path {
				case "/v1/apps/alpha":
					appReads.Add(1)
					_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
				case "/v1/projects/site":
					projectReads.Add(1)
					_ = enc.Encode(api.ProjectResponse{ProjectSummaryResponse: api.ProjectSummaryResponse{ID: "project-one", Slug: "site"},
						Workloads: []api.ProjectWorkloadResponse{{Slug: "alpha"}}})
				case "/v1/projects/site/environments/staging":
					id := "env-one"
					if environmentReads.Add(1) > 1 && mode != "many" {
						id = "replacement"
					}
					_ = enc.Encode(api.ProjectEnvironmentResponse{ID: id, ProjectID: "project-one", Slug: "staging"})
				case "/v1/apps/alpha/deployments":
					q := r.URL.Query()
					if q.Get("status") != "failed" || q.Has("environment") {
						t.Error("wrong history selection")
					}
					page := api.DeploymentListResponse{FiltersApplied: true}
					for i := range 100 {
						page.Items = append(page.Items, api.DeploymentResponse{ID: "release-" + strconv.Itoa(i), AppID: "app-one", Scope: "staging", Status: "failed"})
					}
					if mode == "lookahead_recreated" {
						page.Items = page.Items[:1]
						if q.Get("before") == "" {
							page.Items[0].Scope, page.Items[0].ID = "default", "visible"
							page.NextBefore = "more"
						}
					}
					_ = enc.Encode(page)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			opts := catalogOptions(t, server.URL, []string{ToolsetCore}, true)
			opts.AllowedApps = map[string]string{"alpha": "app-one"}
			opts.Environments.Named["site/staging"] = EnvironmentGrant{Project: "site", ProjectID: "project-one", Environment: "staging", EnvironmentID: "env-one", Apps: opts.AllowedApps}
			agent := workflowAgent(t, server, opts)
			limit := 100
			if mode == "lookahead_recreated" {
				limit = 1
			}
			page := agent.call(historyPageTool, map[string]any{"app": "alpha", "status": "failed", "limit": limit}, mode != "many")
			if environmentReads.Load() != 2 || projectReads.Load() != 2 || appReads.Load() > 10 {
				t.Fatalf("unexpected access reads: project=%d environment=%d app=%d", projectReads.Load(), environmentReads.Load(), appReads.Load())
			}
			if mode == "many" {
				if len(decodeField[[]deploymentView](t, page, "items")) != 100 {
					t.Fatal("lost consented deployments")
				}
			} else if decodeField[string](t, page, "code") != "environment_access_denied" || page["items"] != nil || page["next_arguments"] != nil {
				t.Fatal("released history after the environment was recreated")
			}
		})
	}
}

func TestDeploymentHistorySparseVisibility(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		limit, visible, total, reads int
		exhausted                    bool
	}{
		{"hidden", 1, 0, 300, 4, false},
		{"refill", 20, 19, 300, 4, false},
		{"lookahead", 1, 1, 300, 4, false},
		{"exhausted", 1, 1, 2000, deploymentScanReads, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				enc := json.NewEncoder(w)
				if r.URL.Path == "/v1/apps/alpha" {
					_ = enc.Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
					return
				}
				if r.URL.Path != "/v1/apps/alpha/deployments" {
					http.NotFound(w, r)
					return
				}
				reads.Add(1)
				q := r.URL.Query()
				n, _ := strconv.Atoi(q.Get("limit"))
				i, _ := strconv.Atoi(q.Get("before"))
				page := api.DeploymentListResponse{Items: []api.DeploymentResponse{}, FiltersApplied: true}
				for ; i < tc.total && len(page.Items) < n; i++ {
					scope := "staging"
					if i < tc.visible {
						scope = "default"
					}
					page.Items = append(page.Items, api.DeploymentResponse{ID: "d-" + strconv.Itoa(i), AppID: "app-one", Scope: scope, Status: "failed"})
				}
				if i < tc.total {
					page.NextBefore = strconv.Itoa(i)
				}
				_ = enc.Encode(page)
			}))
			defer server.Close()
			a := workflowAgent(t, server, catalogOptions(t, server.URL, []string{ToolsetCore}, true))
			page := a.call(historyPageTool, map[string]any{"app": "alpha", "limit": tc.limit, "status": "failed"}, tc.exhausted)
			if int(reads.Load()) != tc.reads || page["next_arguments"] != nil {
				t.Fatalf("unexpected continuation or scan cost: %d reads", reads.Load())
			}
			if tc.exhausted {
				if decodeField[string](t, page, "code") != "deployment_scan_limit" || page["items"] != nil || page["next_before"] != nil {
					t.Fatal("scan exhaustion exposed a partial result")
				}
			} else if len(decodeField[[]deploymentView](t, page, "items")) != tc.visible || decodeField[string](t, page, "next_before") != "" {
				t.Fatal("hidden rows changed the visible result")
			}
		})
	}
}
