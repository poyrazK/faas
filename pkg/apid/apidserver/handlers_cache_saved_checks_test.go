package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCacheSavedChecksRunMetadataAndRevalidateDeletedRule(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, env, "shop")
	apidserver.MustSeedApp(t, env, "other")
	store := *env.Store()
	rule, err := store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID: (*env.Acct()).ID, AppID: appID, Enabled: true,
		Kind: state.EdgeRuleKindCache, MatchHost: "*", MatchPath: "/api/pricing",
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const host = "prices.example.com"
	path := "/api/%70ricing?" + strings.Repeat("x&", 1950) + "currency=USD&currency=CAD"
	if _, err := store.CreateCustomDomain(t.Context(), host, appID, "challenge"); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDomainVerified(t.Context(), host); err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		var input api.CacheInspectControlRequest
		if r.URL.Path != "/v1/internal/apps/shop/cache-inspect" || r.Method != http.MethodPost ||
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<10)).Decode(&input) != nil || input.AppID != appID || input.RuleID != rule.ID ||
			input.Host != host || input.Path != path {
			t.Errorf("unexpected cache metadata request: %s %s %+v", r.Method, r.URL, input)
		}
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: appID, RuleID: rule.ID, Result: api.CacheInspectResult{State: "fresh", Tier: "local", ContentVersion: "pricing-41", AgeSeconds: new(int64), FreshForSeconds: new(int64)},
		})
	}))
	defer gateway.Close()
	(*env.S()).WithGatewaydControlURL(gateway.URL)
	const base = "/v1/apps/shop/cache-saved-checks"
	request := api.CacheSavedCheckRequest{RuleID: rule.ID, Inspection: api.CacheInspectRequest{Host: host, Path: path}}
	rec := env.Do(t, http.MethodPost, base, request, nil)
	var saved api.CacheSavedCheck
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &saved) != nil ||
		saved.ID == "" || saved.LastRun != nil || saved.Inspection.Path != path || reads.Load() != 0 {
		t.Fatalf("save: %d %s, gateway reads %d", rec.Code, rec.Body, reads.Load())
	}
	checkPath := base + "/" + saved.ID
	runPath := checkPath + "/run"
	readToken, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateAPIKey(t.Context(), (*env.Acct()).ID, hash, "cache reader", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	reader := env
	*reader.Key() = readToken
	if response := reader.Do(t, http.MethodGet, base, nil, nil); response.Code != http.StatusOK {
		t.Fatalf("read-only caller could not list saved checks: %d %s", response.Code, response.Body)
	}
	if response := reader.Do(t, http.MethodPost, runPath, nil, nil); response.Code != http.StatusForbidden || reads.Load() != 0 {
		t.Fatalf("read-only caller could run a saved check: %d %s", response.Code, response.Body)
	}
	rec = env.Do(t, http.MethodPost, "/v1/apps/other/cache-saved-checks/"+saved.ID+"/run?all_gateways=true", nil, nil)
	if rec.Code != http.StatusNotFound || reads.Load() != 0 {
		t.Fatalf("another app could replay the check: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, http.MethodPost, runPath, nil, nil)
	var run api.CacheSavedCheck
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &run) != nil ||
		run.LastRun == nil || run.LastRun.CheckedAt.IsZero() || run.LastRun.Result == nil ||
		run.LastRun.Result.State != "fresh" || run.LastRun.ExpectedContentVersion != "" || reads.Load() != 1 {
		t.Fatalf("run: %d %s, gateway reads %d", rec.Code, rec.Body, reads.Load())
	}
	rec = env.Do(t, http.MethodPost, runPath+"?all_gateways=maybe", nil, nil)
	if rec.Code != http.StatusUnprocessableEntity || reads.Load() != 1 {
		t.Fatalf("invalid scope: %d %s, reads %d", rec.Code, rec.Body, reads.Load())
	}
	for _, invalid := range []any{map[string]string{}, map[string]string{"expected_content_version": "v1,v2"}} {
		if result := env.Do(t, http.MethodPatch, checkPath, invalid, nil); result.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid version: %d %s", result.Code, result.Body)
		}
	}
	version := map[string]string{"expected_content_version": "pricing-42"}
	rec = env.Do(t, http.MethodPatch, "/v1/apps/other/cache-saved-checks/"+saved.ID, version, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("another app could edit the expected version: %d %s", rec.Code, rec.Body)
	}
	rec = env.Do(t, http.MethodPatch, checkPath, version, nil)
	var configured api.CacheSavedCheck
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &configured) != nil ||
		configured.ExpectedContentVersion != "pricing-42" || configured.LastRun == nil ||
		configured.LastRun.ExpectedContentVersion != "" || reads.Load() != 1 {
		t.Fatalf("set expected version: %d %s, reads %d", rec.Code, rec.Body, reads.Load())
	}
	rec = env.Do(t, http.MethodPost, runPath+"?all_gateways=true", nil, nil)
	var all api.CacheSavedCheck
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &all) != nil ||
		all.LastRun == nil || all.LastRun.Result != nil || len(all.LastRun.Gateways) != 1 ||
		all.LastRun.ExpectedContentVersion != "pricing-42" ||
		!all.LastRun.Gateways[0].Responded || all.LastRun.Gateways[0].Result.ContentVersion != "pricing-41" ||
		all.LastRun.Gateways[0].CheckedAt.IsZero() || reads.Load() != 2 {
		t.Fatalf("all gateways: %d %s, reads %d", rec.Code, rec.Body, reads.Load())
	}
	rec = env.Do(t, http.MethodPatch, checkPath, map[string]string{"expected_content_version": ""}, nil)
	var cleared api.CacheSavedCheck
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &cleared) != nil ||
		cleared.ExpectedContentVersion != "" || cleared.LastRun == nil ||
		cleared.LastRun.ExpectedContentVersion != "pricing-42" || reads.Load() != 2 {
		t.Fatalf("clear expected version: %d %s, reads %d", rec.Code, rec.Body, reads.Load())
	}
	if err := store.DeleteEdgeRule(t.Context(), rule.ID); err != nil {
		t.Fatal(err)
	}
	rec = env.Do(t, http.MethodPost, runPath+"?all_gateways=true", nil, nil)
	var list []api.CacheSavedCheck
	reply := env.Do(t, http.MethodGet, base, nil, nil)
	if rec.Code != http.StatusOK || reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &list) != nil ||
		len(list) != 1 || list[0].LastRun == nil || !list[0].LastRun.NeedsUpdate || list[0].LastRun.Detail == "" ||
		list[0].LastRun.Result != nil || len(list[0].LastRun.Gateways) != 0 || reads.Load() != 2 {
		t.Fatalf("invalidated rule: run %d %s, list %d %s, gateway reads %d", rec.Code, rec.Body, reply.Code, reply.Body, reads.Load())
	}
	if rec := env.Do(t, http.MethodDelete, base+"/"+saved.ID, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, http.MethodPost, runPath, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("deleted check was still runnable: %d %s", rec.Code, rec.Body)
	}
}

func TestCacheSavedCheckReturnsRequestedRunDuringConcurrentRuns(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	appID := apidserver.MustSeedApp(t, env, "shop")
	store := *env.Store()
	rule, err := store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID: (*env.Acct()).ID, AppID: appID, Enabled: true,
		Kind: state.EdgeRuleKindCache, MatchHost: "*", MatchPath: "/api/pricing",
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inspection := api.CacheSavedCheckRequest{RuleID: rule.ID, Inspection: api.CacheInspectRequest{Host: "shop.gregale.dev", Path: rule.MatchPath}}
	saved, err := store.CreateCacheSavedCheck(t.Context(), appID, inspection)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetCacheSavedCheckVersion(t.Context(), appID, saved.ID, "pricing-42"); err != nil {
		t.Fatal(err)
	}

	started, resume := make(chan struct{}), make(chan struct{})
	resumeFleet := sync.OnceFunc(func() { close(resume) })
	var reads atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := "pricing-42"
		if reads.Add(1) == 1 {
			close(started)
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
			version = "pricing-41"
		}
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: appID, RuleID: rule.ID,
			Result: api.CacheInspectResult{State: "fresh", Tier: "local", ContentVersion: version,
				AgeSeconds: new(int64), FreshForSeconds: new(int64)},
		})
	}))
	defer gateway.Close()
	defer resumeFleet()
	(*env.S()).WithGatewaydControlURL(gateway.URL)
	runPath := "/v1/apps/shop/cache-saved-checks/" + saved.ID + "/run"

	fleet := make(chan *httptest.ResponseRecorder, 1)
	go func() { fleet <- env.Do(t, http.MethodPost, runPath+"?all_gateways=true", nil, nil) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("fleet inspection did not start")
	}
	single := env.Do(t, http.MethodPost, runPath, nil, nil)
	resumeFleet()
	var result api.CacheSavedCheck
	if single.Code != http.StatusOK || json.Unmarshal(single.Body.Bytes(), &result) != nil ||
		result.LastRun == nil || result.LastRun.Result == nil || result.LastRun.Result.ContentVersion != "pricing-42" {
		t.Fatalf("single inspection = %d %s", single.Code, single.Body)
	}
	select {
	case response := <-fleet:
		var result api.CacheSavedCheck
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
			result.LastRun == nil || result.LastRun.Result != nil || len(result.LastRun.Gateways) != 1 ||
			result.LastRun.Gateways[0].Result.ContentVersion != "pricing-41" {
			t.Fatalf("fleet inspection = %d %s", response.Code, response.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fleet inspection did not finish")
	}
	current, err := store.GetCacheSavedCheck(t.Context(), appID, saved.ID)
	if err != nil || current.LastRun == nil || current.LastRun.Result == nil ||
		!current.LastRun.CheckedAt.Equal(result.LastRun.CheckedAt) || current.LastRun.Result.ContentVersion != "pricing-42" {
		t.Fatalf("latest recorded inspection = %+v, error = %v", current.LastRun, err)
	}
}
