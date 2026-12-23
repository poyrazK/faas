package agentcontexts_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

func TestHandlerContexts(t *testing.T) {
	srv := server(t, &agentcontexts.Handler{Store: openStore(t)})
	base := srv.URL + "/v1/agent-contexts"
	const shop = `{"name":"shop","sources":[{"name":"code","kind":"git","repository":"acme/shop","ref":"main"},` +
		`{"name":"deps","kind":"deps","command":"npm ci","lockfiles":["package-lock.json"]}],"permissions":{"deliveries":["pr:agent/*"]}}`
	var c api.AgentContext
	if resp, out := do(t, "POST", base, strings.NewReader(shop), &c); resp.StatusCode != http.StatusCreated ||
		c.Refresh != "push" || c.Sources[1].In != "code" || c.LastBuild == nil || c.LastBuild.State != "pending" {
		t.Fatalf("create: %d %s", resp.StatusCode, out)
	}
	for name, tc := range map[string]struct {
		body   string
		status int
		code   string
	}{
		"duplicate":  {shop, http.StatusConflict, "agent_context_exists"},
		"dynamic":    {`{"name":"db","sources":[{"name":"db","kind":"database"}]}`, http.StatusBadRequest, "agent_context_source_unsupported"},
		"bad source": {`{"name":"x","sources":[{"name":"c","kind":"git","repository":"nope","ref":"main"}]}`, http.StatusBadRequest, "agent_context_invalid_source"},
		"bad name":   {`{"name":"Shop","sources":[]}`, http.StatusBadRequest, "agent_context_invalid_name"},
		"bad body":   {`{`, http.StatusBadRequest, api.CodeValidation},
		"too many":   {`{"name":"many","sources":[` + strings.Repeat(`{"name":"p","kind":"package","package":"d@live"},`, 20) + `{"name":"q","kind":"package","package":"d@live"}]}`, http.StatusForbidden, "agent_context_too_many_sources"},
	} {
		if resp, out := do(t, "POST", base, strings.NewReader(tc.body), nil); resp.StatusCode != tc.status || !strings.Contains(out, tc.code) {
			t.Errorf("%s: %d %s; want %d %s", name, resp.StatusCode, out, tc.status, tc.code)
		}
	}
	var list api.AgentContextDriveList
	if resp, out := do(t, "GET", base, nil, &list); resp.StatusCode != http.StatusOK || len(list.Contexts) != 1 {
		t.Fatalf("list: %d %s", resp.StatusCode, out)
	}
	var b api.AgentContextBuild
	if resp, out := do(t, "POST", base+"/shop/builds", strings.NewReader(`{}`), &b); resp.StatusCode != http.StatusAccepted || b.ID != c.LastBuild.ID {
		t.Fatalf("build: %d %s", resp.StatusCode, out)
	}
	var builds api.AgentContextBuildList
	if resp, out := do(t, "GET", base+"/shop/builds?limit=5", nil, &builds); resp.StatusCode != http.StatusOK || len(builds.Builds) != 1 {
		t.Fatalf("builds: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "GET", base+"/shop/builds?limit=0", nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad limit: %d", resp.StatusCode)
	}
	var versions api.AgentContextDriveVersionList
	if resp, out := do(t, "GET", base+"/shop/versions", nil, &versions); resp.StatusCode != http.StatusOK || len(versions.Versions) != 0 {
		t.Fatalf("versions: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "PATCH", base+"/shop", strings.NewReader(`{"description":"Storefront","refresh":"manual"}`), &c); resp.StatusCode != http.StatusOK ||
		c.Description != "Storefront" || c.Refresh != "manual" {
		t.Fatalf("patch: %d %s", resp.StatusCode, out)
	}
	if resp, out := do(t, "PATCH", base+"/shop", strings.NewReader(`{"refresh":"hourly"}`), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad patch: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "DELETE", base+"/shop", nil, nil); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", resp.StatusCode)
	}
	if resp, out := do(t, "GET", base+"/shop", nil, nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(out, "agent_context_not_found") {
		t.Fatalf("get deleted: %d %s", resp.StatusCode, out)
	}
	if resp, _ := do(t, "GET", base+"/Bad", nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad name: %d", resp.StatusCode)
	}
}
