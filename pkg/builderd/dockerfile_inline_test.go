// adr: 20261207190000
package builderd

import (
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

// A Compose inline Dockerfile builds with Docker whatever the source holds,
// read from the deployment's frozen options before the app's.
func TestHasInlineDockerfile(t *testing.T) {
	inline := &api.DockerfileBuildOptions{Inline: "FROM alpine\n"}
	plain := &api.DockerfileBuildOptions{Target: "web"}
	profile := func(options *api.DockerfileBuildOptions) state.Deployment {
		raw, err := json.Marshal(frameworkprofile.Profile{Version: frameworkprofile.Version, Framework: "docker", DockerfileBuild: options})
		if err != nil {
			t.Fatal(err)
		}
		return state.Deployment{InferredProfile: raw}
	}
	for _, tc := range []struct {
		name string
		app  state.App
		dep  state.Deployment
		want bool
	}{
		{"app options", state.App{Manifest: state.AppManifest{DockerfileBuild: inline}}, state.Deployment{}, true},
		{"frozen options", state.App{}, profile(inline), true},
		{"frozen options win", state.App{Manifest: state.AppManifest{DockerfileBuild: inline}}, profile(plain), false},
		// A deployment frozen before the app gained the inline Dockerfile
		// keeps its own framework and Dockerfile.
		{"frozen profile without options", state.App{Manifest: state.AppManifest{DockerfileBuild: inline}}, profile(nil), false},
		{"none", state.App{}, state.Deployment{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasInlineDockerfile(tc.app, tc.dep); got != tc.want {
				t.Fatalf("hasInlineDockerfile = %v, want %v", got, tc.want)
			}
			options, _, _, err := selectDockerfileBuild(tc.app, tc.dep, false, FrameworkDocker, true)
			if err != nil {
				t.Fatal(err)
			}
			if got := options.InlineDockerfile() != ""; got != tc.want {
				t.Fatalf("selected options %+v carry an inline Dockerfile = %v, want %v", options, got, tc.want)
			}
		})
	}
}
