package imaged

// adr: 20261130140000

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state"
)

// An uploaded image's frozen Compose command and entrypoint replace the
// image's own, as applyComposeProcess does for a pulled image; a profile
// without one, or a built image's, keeps the image config.
func TestApplyUploadedImageCommand(t *testing.T) {
	image := oci.Config{Entrypoint: []string{"/docker-entrypoint.sh"}, Cmd: []string{"nginx"}}
	cases := []struct {
		name           string
		uploaded       bool
		cmd            []string
		entrypoint     *[]string
		wantEntrypoint []string
		wantCmd        []string
	}{
		{"no override", true, nil, nil, image.Entrypoint, image.Cmd},
		{"command keeps the entrypoint", true, []string{"serve"}, nil, image.Entrypoint, []string{"serve"}},
		{"entrypoint drops the image cmd", true, nil, &[]string{"tini", "--"}, []string{"tini", "--"}, nil},
		{"entrypoint and command", true, []string{"serve"}, &[]string{"tini", "--"}, []string{"tini", "--"}, []string{"serve"}},
		{"built image is untouched", false, []string{"serve"}, nil, image.Entrypoint, image.Cmd},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			profile := frameworkprofile.Profile{Version: frameworkprofile.Version}
			if tc.uploaded {
				profile = frameworkprofile.ForUploadedImage("sha256:abc", "local/web:dev", 0)
			}
			if tc.cmd != nil || tc.entrypoint != nil {
				var process *api.ComposeProcess
				if tc.entrypoint != nil {
					process = &api.ComposeProcess{Entrypoint: tc.entrypoint}
				}
				command, err := frameworkprofile.NewImageCommand(tc.cmd, process)
				if err != nil {
					t.Fatal(err)
				}
				profile.ImageCommand = command
			}
			raw, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			got, err := applyUploadedImageCommand(image, state.Deployment{InferredProfile: raw})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got.Entrypoint, tc.wantEntrypoint) || !slices.Equal(got.Cmd, tc.wantCmd) {
				t.Fatalf("entrypoint=%q cmd=%q, want %q %q", got.Entrypoint, got.Cmd, tc.wantEntrypoint, tc.wantCmd)
			}
		})
	}
}
