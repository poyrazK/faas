package builderd

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSelectFunctionImage(t *testing.T) {
	image := &api.FunctionImage{Packages: []string{"ffmpeg"}}
	fn := state.App{Type: state.AppTypeFunction, Runtime: "python312", Manifest: state.AppManifest{FunctionImage: image}}
	if got, err := selectFunctionImage(fn, FrameworkPython); err != nil || got != image {
		t.Fatalf("function image = %v, %v", got, err)
	}
	if _, err := selectFunctionImage(fn, FrameworkDocker); err == nil {
		t.Error("a Dockerfile build ignored the image")
	}
	fn.Runtime = "go124"
	if _, err := selectFunctionImage(fn, FrameworkGo); err == nil {
		t.Error("go124 has no package manager and was accepted")
	}
	fn.Type = state.AppTypeApp
	if got, err := selectFunctionImage(fn, FrameworkNode); err != nil || got != nil {
		t.Errorf("container app image = %v, %v", got, err)
	}
}

func TestFunctionImageSeparatesCacheEntries(t *testing.T) {
	plain := testBuildCacheRecipe("source", FrameworkNode, api.PlanPro, "base")
	extended := plain
	extended.FunctionImage = &api.FunctionImage{Packages: []string{"ffmpeg"}}
	a, errA := plain.key()
	b, errB := extended.key()
	if errA != nil || errB != nil || a == b {
		t.Fatalf("keys %q %q, %v %v", a, b, errA, errB)
	}
}
