// adr: 20261207173000
package builderd

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// build.ssh keys are app secrets loaded with the build secrets, each name
// once.
func TestBuildSecretRefsIncludeSSHKeys(t *testing.T) {
	options := &api.DockerfileBuildOptions{
		Secrets: []api.DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}},
		SSH:     []api.DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "key", Secret: "NPM_TOKEN"}},
	}
	var names []string
	for _, ref := range buildSecretRefs(options) {
		names = append(names, ref.Secret)
	}
	if want := []string{"NPM_TOKEN", "BUILD_SSH_KEY"}; !slices.Equal(names, want) {
		t.Fatalf("refs = %q, want %q", names, want)
	}
	if buildSecretRefs(nil) != nil {
		t.Fatal("nil options have refs")
	}
}
