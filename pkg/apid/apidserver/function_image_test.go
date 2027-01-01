package apidserver_test

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261225170000: function_image is set by PATCH, shown on the app,
// cleared by {}, and refused where it cannot be built.
func TestAppFunctionImagePatch(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	for slug, app := range map[string]state.App{
		"thumbs": {Type: state.AppTypeFunction, Runtime: "node24"},
		"gofn":   {Type: state.AppTypeFunction, Runtime: "go124"},
		"web":    {Type: state.AppTypeApp, Runtime: "node24"},
	} {
		app.AccountID, app.Slug, app.RAMMB, app.MaxConcurrency, app.Status = e.Acct().ID, slug, 256, 2, state.AppActive
		if _, err := store.CreateApp(t.Context(), app); err != nil {
			t.Fatal(err)
		}
	}
	image := &api.FunctionImage{Packages: []string{"ffmpeg"}, Run: []string{"ffmpeg -version"}}
	patch := func(slug string, image *api.FunctionImage) api.AppResponse {
		t.Helper()
		rec := e.Do(t, "PATCH", "/v1/apps/"+slug, api.UpdateAppRequest{FunctionImage: image}, nil)
		if rec.Code != 200 {
			t.Fatalf("patch %s: %d %s", slug, rec.Code, rec.Body)
		}
		var out api.AppResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := patch("thumbs", image); !out.FunctionImage.Equal(image) {
		t.Fatalf("function_image = %+v, want %+v", out.FunctionImage, image)
	}
	idle := 120
	if rec := e.Do(t, "PATCH", "/v1/apps/thumbs", api.UpdateAppRequest{IdleTimeoutS: &idle}, nil); rec.Code != 200 {
		t.Fatalf("patch another setting: %d %s", rec.Code, rec.Body)
	}
	if stored, err := store.AppBySlug(t.Context(), "thumbs"); err != nil || !stored.Manifest.FunctionImage.Equal(image) {
		t.Fatalf("stored function_image = %+v, %v after another change", stored.Manifest.FunctionImage, err)
	}
	if out := patch("thumbs", &api.FunctionImage{}); out.FunctionImage != nil {
		t.Fatalf("function_image = %+v after clearing", out.FunctionImage)
	}
	for slug, refused := range map[string]*api.FunctionImage{
		"gofn": image, "web": image, "thumbs": {Packages: []string{"ffmpeg; rm -rf /"}},
	} {
		rec := e.Do(t, "PATCH", "/v1/apps/"+slug, api.UpdateAppRequest{FunctionImage: refused}, nil)
		apidserver.AssertProblem(t, rec, 400, api.CodeValidation)
	}
}
