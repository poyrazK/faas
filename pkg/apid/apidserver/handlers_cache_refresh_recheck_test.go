package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type cacheRecheckTestStore struct {
	*state.MemStore // teststorecheck:allow the statetest wrapper hides the optional cache publication store this handler type-asserts
	cachePublicationStore
	publish           state.ResponseCachePublication
	unavailableRuleID string
	undo              *api.CacheRefreshUndo
	undoErr           error
}

func (s *cacheRecheckTestStore) ResponseCachePublicationUndoInfo(context.Context, string) (*api.CacheRefreshUndo, error) {
	return s.undo, s.undoErr
}

func (s *cacheRecheckTestStore) GetEdgeRuleByID(ctx context.Context, id string) (state.EdgeRule, error) {
	if s.unavailableRuleID != "" && id == s.unavailableRuleID {
		return state.EdgeRule{}, errors.New("rule lookup temporarily unavailable")
	}
	return s.MemStore.GetEdgeRuleByID(ctx, id)
}

func (s *cacheRecheckTestStore) GetResponseCachePublication(_ context.Context, appID, ruleID, receiptID string) (state.ResponseCachePublication, error) {
	if appID == s.publish.AppID && receiptID == s.publish.ID {
		for _, route := range s.publish.Routes() {
			if route.RuleID == ruleID {
				return s.publish, nil
			}
		}
	}
	return state.ResponseCachePublication{}, state.ErrNotFound
}

func TestCacheRefreshRecheckUsesConfirmedReceiptAndSelectedRoute(t *testing.T) {
	env := setup(t, api.PlanPro)
	appID := mustSeedApp(t, env, "shop")
	otherAppID := mustSeedApp(t, env, "other")
	createRule := func(app, path string) state.EdgeRule {
		t.Helper()
		rule, err := env.store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
			AccountID: env.acct.ID, AppID: app, Enabled: true, Kind: state.EdgeRuleKindCache,
			MatchHost: "*", MatchPath: path,
			Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindCache, Cache: &state.EdgeRuleCacheAction{MaxAgeSeconds: 60}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rule
	}
	primary := createRule(appID, "/api/pricing")
	secondary := createRule(appID, "/api/plans")
	unrelated := createRule(appID, "/api/other")
	removed := createRule(appID, "/api/catalog")
	foreign := createRule(otherAppID, "/api/plans")
	const host = "shop.gregale.dev"
	store := &cacheRecheckTestStore{MemStore: env.store, publish: state.ResponseCachePublication{
		ID: "9a66e9b2-41e3-4f23-8ce2-05769657c51e", AppID: appID, RuleID: primary.ID,
		Host: host, Path: primary.MatchPath, ExpectedReleaseID: "pricing-42",
		State: "active", ConfirmedAt: time.Now().Add(-time.Minute), FreshUntil: time.Now().Add(-time.Second),
		AdditionalRoutes: []state.ResponseCachePublicationRoute{
			{RuleID: secondary.ID, Path: secondary.MatchPath},
			{RuleID: removed.ID, Path: removed.MatchPath},
		},
	}}
	var reads atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/internal/apps/shop"+api.CacheInspectBatchControlSuffix {
			// Simulate the response from an old gateway's control dispatcher.
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		reads.Add(1)
		var input api.CacheInspectControlRequest
		if r.URL.Path != "/v1/internal/apps/shop/cache-inspect" || r.Method != http.MethodPost ||
			json.NewDecoder(r.Body).Decode(&input) != nil || input.AppID != appID || input.Host != host {
			t.Errorf("unexpected gateway inspection: %s %s %+v", r.Method, r.URL.Path, input)
		}
		version := "pricing-41"
		switch {
		case input.RuleID == primary.ID && input.Path == primary.MatchPath:
			version = "pricing-42"
		case input.RuleID == secondary.ID && input.Path == secondary.MatchPath:
		case input.RuleID == removed.ID && input.Path == removed.MatchPath:
		default:
			t.Errorf("gateway received a route that could not be checked: %+v", input)
		}
		_ = json.NewEncoder(w).Encode(api.CacheInspectControlResponse{
			AppID: appID, RuleID: input.RuleID, Result: api.CacheInspectResult{
				State: "fresh", Tier: "shared", ContentVersion: version,
				AgeSeconds: new(int64), FreshForSeconds: new(int64),
			},
		})
	}))
	defer gateway.Close()
	env.s = newServer(store, nil, "gregale.dev", noopNotifier{}).WithGatewaydControlURL(gateway.URL)
	env.h = env.s.handler()
	recheck := func(app, rule, receipt, path string) *httptest.ResponseRecorder {
		t.Helper()
		return env.do(t, http.MethodPost, "/v1/apps/"+app+"/edge-rules/"+rule+"/cache-refresh/"+receipt+"/recheck",
			api.CacheRefreshRecheckRequest{Path: path}, nil)
	}

	id := store.publish.ID
	for _, test := range []struct {
		app, rule, receipt, path string
		status                   int
	}{
		{"other", foreign.ID, id, secondary.MatchPath, http.StatusNotFound},
		{"shop", unrelated.ID, id, secondary.MatchPath, http.StatusNotFound},
		{"shop", primary.ID, "bad-id", secondary.MatchPath, http.StatusBadRequest},
		{"shop", primary.ID, id, unrelated.MatchPath, http.StatusUnprocessableEntity},
		{"shop", primary.ID, id, secondary.MatchPath + "?currency=USD", http.StatusUnprocessableEntity},
	} {
		if rec := recheck(test.app, test.rule, test.receipt, test.path); rec.Code != test.status {
			t.Fatalf("unexpected response for %+v: %d %s", test, rec.Code, rec.Body)
		}
	}
	store.publish.State = "publishing"
	if rec := recheck("shop", primary.ID, id, secondary.MatchPath); rec.Code != http.StatusConflict {
		t.Fatalf("unconfirmed publish: %d %s", rec.Code, rec.Body)
	}
	store.publish.State = "active"
	store.publish.ExpectedReleaseID = ""
	if rec := recheck("shop", primary.ID, id, secondary.MatchPath); rec.Code != http.StatusConflict {
		t.Fatalf("unverified publish: %d %s", rec.Code, rec.Body)
	}
	store.publish.ExpectedReleaseID = "pricing-42"
	store.publish.Host = "detached.example.test"
	if rec := recheck("shop", primary.ID, id, secondary.MatchPath); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("detached domain: %d %s", rec.Code, rec.Body)
	}
	store.publish.Host = host
	if reads.Load() != 0 {
		t.Fatalf("rejected requests made %d gateway reads", reads.Load())
	}

	t.Run("receipt survives unavailable undo details", func(t *testing.T) {
		path := "/v1/apps/shop/edge-rules/" + primary.ID + "/cache-refresh?receipt_id=" + id
		readReceipt := func() api.CacheRefreshReceipt {
			t.Helper()
			rec := env.do(t, http.MethodGet, path, nil, nil)
			var receipt api.CacheRefreshReceipt
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil ||
				receipt.ID != id || receipt.State != "active" || receipt.ExpectedReleaseID != store.publish.ExpectedReleaseID {
				t.Fatalf("confirmed receipt = %d %s", rec.Code, rec.Body)
			}
			return receipt
		}
		store.undo = &api.CacheRefreshUndo{ReleaseID: "pricing-41"}
		t.Cleanup(func() { store.undo, store.undoErr = nil, nil })
		if receipt := readReceipt(); receipt.Undo == nil || receipt.Undo.ReleaseID != store.undo.ReleaseID {
			t.Fatalf("missing available undo details: %+v", receipt.Undo)
		}
		store.undoErr = errors.New("undo data unavailable")
		if receipt := readReceipt(); receipt.Undo != nil {
			t.Fatalf("unexpected undo details on lookup failure: %+v", receipt.Undo)
		}
	})

	rec := recheck("shop", primary.ID, id, secondary.MatchPath)
	var result api.CacheRefreshRecheckResult
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.ReceiptID != id ||
		result.Host != store.publish.Host || result.Path != secondary.MatchPath ||
		result.ExpectedContentVersion != "pricing-42" || result.CheckedAt.IsZero() || len(result.Gateways) != 1 ||
		!result.Gateways[0].Responded || result.Gateways[0].Result.ContentVersion != "pricing-41" || reads.Load() != 1 {
		t.Fatalf("recheck: %d %s, gateway reads %d", rec.Code, rec.Body, reads.Load())
	}

	t.Run("group preserves results when a rule is removed", func(t *testing.T) {
		if err := env.store.DeleteEdgeRule(t.Context(), removed.ID); err != nil {
			t.Fatal(err)
		}
		groupPath := "/v1/apps/shop/edge-rules/" + primary.ID + "/cache-refresh/" + id + "/recheck-all"
		foreignPath := "/v1/apps/other/edge-rules/" + foreign.ID + "/cache-refresh/" + id + "/recheck-all"
		if denied := env.do(t, http.MethodPost, foreignPath, nil, nil); denied.Code != http.StatusNotFound {
			t.Fatalf("another app could recheck the receipt: %d %s", denied.Code, denied.Body)
		}
		rec := env.do(t, http.MethodPost, groupPath, nil, nil)
		var group api.CacheRefreshGroupRecheckResult
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(rec.Body.Bytes(), &group) != nil || group.ReceiptID != id ||
			group.Host != host || group.ExpectedContentVersion != "pricing-42" ||
			group.CheckedAt.IsZero() || len(group.Routes) != 3 || reads.Load() != 3 {
			t.Fatalf("group recheck: %d %s, gateway reads %d", rec.Code, rec.Body, reads.Load())
		}
		first, second, third := group.Routes[0], group.Routes[1], group.Routes[2]
		if first.Path != primary.MatchPath || len(first.Gateways) != 1 || first.Gateways[0].Result.ContentVersion != "pricing-42" ||
			second.Path != secondary.MatchPath || len(second.Gateways) != 1 || second.Gateways[0].Result.ContentVersion != "pricing-41" ||
			third.Path != removed.MatchPath || len(third.Gateways) != 0 || third.Detail == "" {
			t.Fatalf("unexpected group routes: %+v", group.Routes)
		}
	})

	t.Run("temporary route validation is retryable", func(t *testing.T) {
		store.unavailableRuleID = secondary.ID
		defer func() { store.unavailableRuleID = "" }()
		groupPath := "/v1/apps/shop/edge-rules/" + primary.ID + "/cache-refresh/" + id + "/recheck-all"
		rec := env.do(t, http.MethodPost, groupPath, nil, nil)
		var group api.CacheRefreshGroupRecheckResult
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &group) != nil || len(group.Routes) != 3 {
			t.Fatalf("group recheck: %d %s", rec.Code, rec.Body)
		}
		if len(group.Routes[0].Gateways) != 1 || !group.Routes[1].Retryable || group.Routes[1].Detail == "" || group.Routes[2].Retryable {
			t.Fatalf("unexpected group results: %+v", group.Routes)
		}
	})

	t.Run("save the selected route and confirm a changed version", func(t *testing.T) {
		savePath := "/v1/apps/shop/edge-rules/" + primary.ID + "/cache-refresh/" + id + "/save-check"
		save := func(path, checkID string, version *string) *httptest.ResponseRecorder {
			t.Helper()
			body := map[string]any{"path": path}
			if checkID != "" {
				body["confirm_update"] = map[string]any{"check_id": checkID, "expected_content_version": version}
			}
			return env.do(t, http.MethodPost, savePath, body, nil)
		}
		decode := func(rec *httptest.ResponseRecorder) api.CacheRefreshSaveCheckResult {
			t.Helper()
			var result api.CacheRefreshSaveCheckResult
			if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
				json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatalf("save response: %d %s", rec.Code, rec.Body)
			}
			return result
		}
		before := reads.Load()
		foreignPath := "/v1/apps/other/edge-rules/" + foreign.ID + "/cache-refresh/" + id + "/save-check"
		if rec := env.do(t, http.MethodPost, foreignPath, map[string]string{"path": secondary.MatchPath}, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("another app could save the receipt route: %d %s", rec.Code, rec.Body)
		}
		if rec := save(unrelated.MatchPath, "", nil); rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("saved a path outside the receipt: %d %s", rec.Code, rec.Body)
		}

		readToken, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := env.store.CreateAPIKey(t.Context(), env.acct.ID, hash, "read-only", []string{api.ScopeAppsRead}); err != nil {
			t.Fatal(err)
		}
		readOnly := env
		readOnly.key = readToken
		if rec := readOnly.do(t, http.MethodPost, savePath, map[string]string{"path": secondary.MatchPath}, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("read-only caller could save a receipt route: %d %s", rec.Code, rec.Body)
		}

		created := decode(save(secondary.MatchPath, "", nil))
		if created.ConfirmationRequired || created.Check.ID == "" || created.Check.RuleID != secondary.ID ||
			created.Check.Inspection.Host != host || created.Check.Inspection.Path != secondary.MatchPath ||
			created.Check.ExpectedContentVersion != "pricing-42" || created.Check.LastRun != nil {
			t.Fatalf("incorrect initial saved check: %+v", created)
		}
		checkID := created.Check.ID
		again := decode(save(secondary.MatchPath, "", nil))
		if again.ConfirmationRequired || again.Check.ID != checkID {
			t.Fatalf("duplicate saved check: %+v", again)
		}
		previous := "pricing-41"
		if _, err := env.store.SetCacheSavedCheckVersion(t.Context(), appID, checkID, previous); err != nil {
			t.Fatal(err)
		}
		run := api.CacheSavedCheckRun{ExpectedContentVersion: previous, CheckedAt: time.Now().UTC()}
		if _, err := env.store.RecordCacheSavedCheckRun(t.Context(), appID, checkID, run); err != nil {
			t.Fatal(err)
		}
		needsConfirmation := decode(save(secondary.MatchPath, "", nil))
		if !needsConfirmation.ConfirmationRequired || needsConfirmation.Check.ID != checkID ||
			needsConfirmation.Check.ExpectedContentVersion != previous {
			t.Fatalf("changed version without confirmation: %+v", needsConfirmation)
		}
		current := "pricing-40"
		if _, err := env.store.SetCacheSavedCheckVersion(t.Context(), appID, checkID, current); err != nil {
			t.Fatal(err)
		}
		stale := decode(save(secondary.MatchPath, checkID, &previous))
		if !stale.ConfirmationRequired || stale.Check.ExpectedContentVersion != current {
			t.Fatalf("overwrote a newer version edit: %+v", stale)
		}
		updated := decode(save(secondary.MatchPath, checkID, &current))
		if updated.ConfirmationRequired || updated.Check.ID != checkID ||
			updated.Check.ExpectedContentVersion != "pricing-42" || updated.Check.LastRun == nil ||
			updated.Check.LastRun.ExpectedContentVersion != previous || reads.Load() != before {
			t.Fatalf("unexpected updated check: %+v, gateway reads %d", updated, reads.Load()-before)
		}
	})

	t.Run("receipt and remaining routes survive primary rule deletion", func(t *testing.T) {
		if err := env.store.DeleteEdgeRule(t.Context(), primary.ID); err != nil {
			t.Fatal(err)
		}
		path := "/v1/apps/shop/edge-rules/" + primary.ID + "/cache-refresh"
		rec := env.do(t, http.MethodGet, path+"?receipt_id="+id, nil, nil)
		var receipt api.CacheRefreshReceipt
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &receipt) != nil || receipt.ID != id || receipt.RuleID != primary.ID {
			t.Fatalf("historical receipt: %d %s", rec.Code, rec.Body)
		}
		rec = env.do(t, http.MethodPost, path+"/"+id+"/recheck-all", nil, nil)
		var group api.CacheRefreshGroupRecheckResult
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &group) != nil || len(group.Routes) != 3 {
			t.Fatalf("historical group recheck: %d %s", rec.Code, rec.Body)
		}
		missing, surviving := group.Routes[0], group.Routes[1]
		if missing.Path != primary.MatchPath || missing.Detail == "" || missing.Retryable || len(missing.Gateways) != 0 ||
			surviving.Path != secondary.MatchPath || len(surviving.Gateways) != 1 || surviving.Gateways[0].Result.ContentVersion != "pricing-41" {
			t.Fatalf("unexpected historical group results: %+v", group.Routes)
		}
	})
}
