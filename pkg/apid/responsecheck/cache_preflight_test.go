package responsecheck

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
)

func TestCachePreflightTrustsOnlyMatchedVerdicts(t *testing.T) {
	target := deploymentcheck.CachePreflightTarget{AppID: uuid.NewString(), Host: "shop.example.test", Routes: []deploymentcheck.CachePreflightRoute{
		{RuleID: uuid.NewString(), Path: "/api/pricing"},
	}}
	deployment := uuid.NewString()
	for _, tc := range []string{"matches", "wrong deployment", "wrong path", "unexpected reason", "redirect"} {
		t.Run(tc, func(t *testing.T) {
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/apps/shop/cache-preflight" || r.URL.Query().Get("deployment_id") != deployment ||
					r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("cache preflight changed the control route or forwarded credentials")
				}
				switch tc {
				case "redirect":
					http.Redirect(w, r, "/must-not-follow", http.StatusFound)
					return
				}
				evidence := deploymentcheck.CachePreflightEvidence{AppID: target.AppID, DeploymentID: deployment, Routes: []api.DeploymentCachePreflightRoute{
					{Path: "/api/pricing", Result: api.CachePreflightNeedsAttention, Reason: "sets_cookie", HTTPStatus: 200},
				}}
				switch tc {
				case "wrong deployment":
					evidence.DeploymentID = uuid.NewString()
				case "wrong path":
					evidence.Routes[0].Path = "/unrelated"
				case "unexpected reason":
					evidence.Routes[0].Reason = "raw-origin-data"
				}
				_ = json.NewEncoder(w).Encode(evidence)
			}))
			defer gateway.Close()
			rows, err := CheckCachePreflight(t.Context(), gateway.URL, "shop", deployment, target)
			if tc == "matches" {
				if err != nil || len(rows) != 1 || rows[0].Reason != "sets_cookie" {
					t.Fatalf("cache result %v, error %v", rows, err)
				}
			} else if err == nil || rows != nil {
				t.Fatalf("accepted unexpected gateway evidence: %v, %v", rows, err)
			}
		})
	}
}

func TestStartCacheCandidateUsesExplicitControlRoute(t *testing.T) {
	const version = "2026-11-27T08:00:00Z"
	target := deploymentcheck.CachePreflightTarget{AppID: uuid.NewString(), Host: "shop.example.test", PlanVersion: version,
		Routes: []deploymentcheck.CachePreflightRoute{{RuleID: uuid.NewString(), Path: "/api/pricing"}}}
	deployment := uuid.NewString()
	for _, tc := range []struct {
		status int
		code   string
	}{
		{status: 204},
		{status: 409, code: api.CodeCachePreflightPlanChanged},
		{status: 504, code: api.CodeCacheCandidateStartTimeout},
	} {
		gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var input deploymentcheck.CachePreflightTarget
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.PlanVersion != version || input.AppID != target.AppID {
				t.Errorf("incorrect start request: %+v, %v", input, err)
			}
			if r.Method != http.MethodPost || r.URL.Path != "/v1/internal/apps/shop/cache-preflight/start" ||
				r.URL.Query().Get("deployment_id") != deployment || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Error("start changed the private path, candidate, or forwarded owner credentials")
			}
			w.WriteHeader(tc.status)
			if tc.code != "" {
				_ = json.NewEncoder(w).Encode(api.NewProblem(tc.status, tc.code, "", "private scheduler detail"))
			}
		}))
		err := StartCachePreflightCandidate(t.Context(), gateway.URL, "shop", deployment, target)
		gateway.Close()
		switch tc.status {
		case 204:
			if err != nil {
				t.Fatal(err)
			}
		case 409:
			if !errors.Is(err, deploymentcheck.ErrCachePreflightPlanChanged) {
				t.Fatalf("plan conflict = %v", err)
			}
		case 504:
			var problem *api.Problem
			if !errors.As(err, &problem) || problem.Code != tc.code || strings.Contains(problem.Detail, "private scheduler detail") {
				t.Fatalf("unsafe start timeout: %v", err)
			}
		}
	}
}
