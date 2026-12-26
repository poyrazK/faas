package gregalemanifest

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestInlineConfigFunctionImage(t *testing.T) {
	want := &api.FunctionImage{Packages: []string{"ffmpeg"}, Run: []string{"ffmpeg -version"}}
	for file, src := range map[string]string{
		"handler.js": `export const config = { image: { packages: ["ffmpeg"], run: ["ffmpeg -version"] } };`,
		"handler.py": "@function(image={\"packages\": [\"ffmpeg\"], \"run\": [\"ffmpeg -version\"]})\ndef handler(event, ctx):\n    return {}\n",
	} {
		cfg, found, err := ParseInlineConfig(file, []byte(src))
		if err != nil || !found || !cfg.Spec.Image.Equal(want) || !cfg.Spec.HasPreDeploySettings() {
			t.Errorf("%s: image %+v found %v err %v", file, cfg.Spec.Image, found, err)
		}
	}
	if _, _, err := ParseInlineConfig("handler.js", []byte(`export const config = { image: { apt: ["ffmpeg"] } };`)); err == nil {
		t.Error("an unknown image key was accepted")
	}
}

func TestFunctionImageSettingsUpdate(t *testing.T) {
	image := &api.FunctionImage{Packages: []string{"ffmpeg"}}
	for name, tc := range map[string]struct {
		spec, app *api.FunctionImage
		changed   bool
	}{
		"omitted keeps the app's": {nil, image, false},
		"new":                     {image, nil, true},
		"same":                    {image, &api.FunctionImage{Packages: []string{"ffmpeg"}}, false},
		"empty clears":            {&api.FunctionImage{}, image, true},
		"empty on none":           {&api.FunctionImage{}, nil, false},
	} {
		update, changed := FunctionSpec{Image: tc.spec}.AppSettingsUpdate(api.AppResponse{FunctionImage: tc.app})
		if changed != tc.changed || changed && update.FunctionImage != tc.spec {
			t.Errorf("%s: changed %v update %+v", name, changed, update.FunctionImage)
		}
	}
}

func TestFunctionImageValidatedWithTheManifest(t *testing.T) {
	m := &Manifest{Functions: []FunctionSpec{{Name: "thumbs", Root: "thumbs", Runtime: "go124", Image: &api.FunctionImage{Packages: []string{"ffmpeg"}}}}}
	if err := m.validateFunctions(api.PlanPro); err == nil || !strings.Contains(err.Error(), "functions[0].image") {
		t.Fatalf("err = %v", err)
	}
}
