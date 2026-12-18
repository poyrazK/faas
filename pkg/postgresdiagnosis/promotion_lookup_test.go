package postgresdiagnosis

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestResolveLatestPromotion(t *testing.T) {
	const envPath = "/v1/orgs/acme/projects/shop/environments/production"
	const failedID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	const unrelatedID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	const matchingID = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	const activeID = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	const otherGraph = "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
	for _, tc := range []struct {
		name, code      string
		expectedDetails int32
	}{
		{name: "match on next page", expectedDetails: 2},
		{name: "bounded history", code: "promotion_lookup_incomplete", expectedDetails: 1},
		{name: "unreadable candidate", code: "promotion_lookup_incomplete", expectedDetails: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := IncidentTarget{AppID: "app-one", ProjectID: "project-one", Scope: "production", Organization: "acme"}
			entry := func(id, status string) api.ProjectEnvironmentPromotionSummaryResponse {
				return api.ProjectEnvironmentPromotionSummaryResponse{PromotionID: id, ProjectSlug: "shop", FromEnvironment: "staging",
					ToEnvironment: target.Scope, Status: status, VerificationStatus: "verified"}
			}
			detail := func(id, graphID string) api.ProjectEnvironmentPromotionStatusResponse {
				return api.ProjectEnvironmentPromotionStatusResponse{PromotionID: id, ProjectSlug: "shop", FromEnvironment: "staging",
					ToEnvironment: target.Scope, Status: "succeeded", VerificationStatus: "verified",
					ReleaseGraph: &api.ProjectEnvironmentPromotionReleaseGraphResponse{TargetReleaseSetID: graphID}}
			}
			var pages, details atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("unexpected write %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				var body any
				switch r.URL.Path {
				case envPath + "/release-sets/active":
					body = api.ProjectReleaseSetResponse{ID: activeID, ProjectID: target.ProjectID, Environment: target.Scope, Active: true,
						CreatedAt: time.Now(), Members: []api.ProjectReleaseSetMemberResponse{{AppID: target.AppID, DeploymentID: "deploy-one"}}}
				case envPath + "/promotions":
					pages.Add(1)
					if r.URL.Query().Get("status") != "succeeded" || r.URL.Query().Get("limit") != "10" {
						t.Errorf("unexpected history filter %s", r.URL)
					}
					switch r.URL.Query().Get("before") {
					case "":
						body = api.ProjectEnvironmentPromotionListResponse{Items: []api.ProjectEnvironmentPromotionSummaryResponse{
							entry(failedID, "failed"), entry(unrelatedID, "succeeded"),
						}, NextBefore: "page-two"}
					case "page-two":
						if tc.name == "bounded history" {
							body = api.ProjectEnvironmentPromotionListResponse{Items: []api.ProjectEnvironmentPromotionSummaryResponse{entry(failedID, "failed")}, NextBefore: "page-three"}
						} else {
							body = api.ProjectEnvironmentPromotionListResponse{Items: []api.ProjectEnvironmentPromotionSummaryResponse{entry(matchingID, "succeeded")}}
						}
					default:
						t.Errorf("unexpected history cursor %s", r.URL)
						http.NotFound(w, r)
						return
					}
				case envPath + "/promotions/" + unrelatedID:
					details.Add(1)
					if tc.name == "unreadable candidate" {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					body = detail(unrelatedID, otherGraph)
				case envPath + "/promotions/" + matchingID:
					details.Add(1)
					body = detail(matchingID, activeID)
				default:
					t.Errorf("unexpected read %s", r.URL)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(body)
			}))
			t.Cleanup(backend.Close)
			client := api.NewClient(backend.URL, "fixture").WithProjectOrganization(target.Organization)
			promotion, unavailable := ResolveLatestPromotion(t.Context(), client, target, "shop")
			expectedPages := int32(2)
			if tc.name == "unreadable candidate" {
				expectedPages = 1
			}
			if details.Load() != tc.expectedDetails || pages.Load() != expectedPages {
				t.Fatalf("pages = %d, details = %d", pages.Load(), details.Load())
			}
			if tc.code == "" {
				if unavailable != nil || promotion.PromotionID != matchingID {
					t.Fatalf("unexpected matched promotion %+v or evidence %+v", promotion, unavailable)
				}
			} else if unavailable == nil || unavailable.Code != tc.code || unavailable.PromotionID != "" || promotion.PromotionID != "" {
				t.Fatalf("unexpected lookup result %+v or evidence %+v", promotion, unavailable)
			}
		})
	}
}
