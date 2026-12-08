// adr: 20261208090000
package imaged

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestApplyAppLifecycleCopiesComposeHosts(t *testing.T) {
	hosts := []api.HostEntry{{Host: "db.internal", IP: "203.0.113.7"}}
	app := state.App{Manifest: state.AppManifest{ProjectHostname: "api-1", ProjectExtraHosts: hosts}}
	manifest := applyAppLifecycle(api.AppManifest{Entrypoint: []string{"/app"}}, app)
	if manifest.Hostname != "api-1" || !reflect.DeepEqual(manifest.ExtraHosts, hosts) {
		t.Fatalf("hostname %q extra_hosts %+v", manifest.Hostname, manifest.ExtraHosts)
	}
	if err := manifest.ValidatePlan(api.PlanFree); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	// The app is the source of truth: an image cannot declare its own.
	image := api.AppManifest{Entrypoint: []string{"/app"}, Hostname: "x", ExtraHosts: hosts}
	if got := applyAppLifecycle(image, state.App{}); got.Hostname != "" || got.ExtraHosts != nil {
		t.Fatalf("image-declared hosts kept: %q %+v", got.Hostname, got.ExtraHosts)
	}
}
