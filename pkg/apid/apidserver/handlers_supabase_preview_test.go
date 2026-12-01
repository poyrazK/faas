package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apisupabase"
)

func TestSupabasePreviewBindingOnlyChangesExactPreview(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	dep := apidserver.MustSeedDeployment(t, e, "supabase-parent")
	parent, err := (*e.Store()).AppBySlug(t.Context(), "supabase-parent")
	if err != nil {
		t.Fatal(err)
	}
	parentPath := "/v1/apps/" + parent.Slug
	production := strings.Repeat("p", 20)
	stage := strings.Repeat("s", 20)
	key := "sb_publishable_" + strings.Repeat("k", 30)
	r := e.Do(t, http.MethodPut, parentPath+"/env/SUPABASE_URL",
		api.PutAppEnvRequest{Value: "https://" + production + ".supabase.co"}, nil)
	if r.Code != 200 {
		t.Fatalf("configure production: %d %s", r.Code, r.Body.String())
	}
	if err := (*e.Store()).MarkDeploymentLive(t.Context(), dep.ID); err != nil {
		t.Fatal(err)
	}
	createPreview := func(number int) api.AppResponse {
		t.Helper()
		row := e.Do(t, http.MethodPost, parentPath+"/previews", api.CreatePreviewRequest{PRNumber: number}, nil)
		var app api.AppResponse
		if row.Code != 201 || json.Unmarshal(row.Body.Bytes(), &app) != nil {
			t.Fatalf("preview provisioning: %d %s", row.Code, row.Body.String())
		}
		return app
	}
	preview := createPreview(42)
	sibling := createPreview(43)
	path := "/v1/apps/" + preview.Slug
	readConfig := e.Do(t, http.MethodGet, path+"/config/revisions?limit=1", nil, nil)
	if readConfig.Code != 200 || readConfig.Header().Get("X-Gregale-Supabase-Preview-Binding") != "v1" ||
		readConfig.Header().Get("X-Gregale-Supabase-Production-Ref") != production {
		t.Fatalf("unexpected support headers %d %v", readConfig.Code, readConfig.Header())
	}
	if prod := e.Do(t, http.MethodGet, parentPath+"/config/revisions?limit=1", nil, nil); prod.Header().Get("X-Gregale-Supabase-Preview-Binding") != "" {
		t.Fatal("advertised preview-only flow on the production app")
	}
	var history api.ListConfigRevisionsResponse
	if err := json.Unmarshal(readConfig.Body.Bytes(), &history); err != nil {
		t.Fatal(err)
	}
	var revision int64
	if len(history.Revisions) > 0 {
		revision = history.Revisions[0].Revision
	}
	body := func(project, parentRef, value string, pr int, id string) api.EnvBatchRequest {
		wire, _ := json.Marshal(apisupabase.Target{ProjectRef: project, ProductionRef: parentRef, PublishableKey: value, PRNumber: pr})
		return api.EnvBatchRequest{RequestID: uuid.NewString(), ExpectedAppID: id, ExpectedRevision: &revision,
			Values: map[string]string{apisupabase.BindingKey: string(wire)}}
	}
	for _, trial := range []struct {
		url  string
		bind api.EnvBatchRequest
		code string
	}{
		{path, body(production, production, key, 42, preview.ID), "supabase_target_is_production"},
		{path, body(stage, stage, key, 42, preview.ID), "supabase_preview_changed"},
		{path, body(stage, production, key, 43, preview.ID), "supabase_preview_changed"},
		{path, body(stage, production, key, 42, sibling.ID), "supabase_preview_unavailable"},
		{parentPath, body(stage, production, key, 42, parent.ID), "supabase_preview_unavailable"},
	} {
		out := e.Do(t, http.MethodPost, trial.url+"/env/batch", trial.bind, nil)
		if out.Code != 409 || !strings.Contains(out.Body.String(), trial.code) {
			t.Fatalf("expected %s: %d %s", trial.code, out.Code, out.Body.String())
		}
	}
	if out := e.Do(t, http.MethodPut, path+"/env/"+apisupabase.BindingKey, api.PutAppEnvRequest{Value: "ignored"}, nil); out.Code != 409 {
		t.Fatalf("single value bypassed guard: %d %s", out.Code, out.Body.String())
	}
	saved := e.Do(t, http.MethodPost, path+"/env/batch", body(stage, production, key, 42, preview.ID), nil)
	if saved.Code != 200 || strings.Contains(saved.Body.String(), key) {
		t.Fatalf("bind: %d %s", saved.Code, saved.Body.String())
	}
	for slug, expected := range map[string]bool{parent.Slug: false, preview.Slug: true, sibling.Slug: false} {
		out := e.Do(t, http.MethodGet, "/v1/apps/"+slug+"/env", nil, nil)
		if out.Code != 200 || strings.Contains(out.Body.String(), apisupabase.BindingKey) != expected {
			t.Fatalf("unexpected binding placement on %s: %d %s", slug, out.Code, out.Body.String())
		}
	}
}
