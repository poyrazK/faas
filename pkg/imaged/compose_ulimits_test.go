// adr: 20261208170000
package imaged

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestApplyAppLifecycleCopiesComposeUlimits(t *testing.T) {
	limits := []api.Ulimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 65536, Hard: 65536}}
	app := state.App{Manifest: state.AppManifest{ProjectUlimits: limits}}
	manifest := applyAppLifecycle(api.AppManifest{Entrypoint: []string{"/app"}}, app)
	if !reflect.DeepEqual(manifest.Ulimits, limits) {
		t.Fatalf("ulimits %+v", manifest.Ulimits)
	}
	if err := manifest.ValidatePlan(api.PlanFree); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	// The app is the source of truth: an image cannot declare its own.
	image := api.AppManifest{Entrypoint: []string{"/app"}, Ulimits: limits}
	if got := applyAppLifecycle(image, state.App{}); got.Ulimits != nil {
		t.Fatalf("image-declared ulimits kept: %+v", got.Ulimits)
	}
}
