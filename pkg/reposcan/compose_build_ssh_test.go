// adr: 20261207173000
package reposcan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeBuildSSH(t *testing.T) {
	for _, tc := range []struct {
		name, ssh string
		want      []api.DockerfileBuildSSH
		warning   string
	}{
		{"default agent", "ssh: [default]",
			[]api.DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}}, ""},
		{"id with a local key file", "ssh:\n        - default\n        - github=~/.ssh/id_ed25519",
			[]api.DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "github", Secret: "BUILD_SSH_KEY_GITHUB"}},
			"build.ssh github: the key file ~/.ssh/id_ed25519 is not uploaded; the build reads the key from the app secret BUILD_SSH_KEY_GITHUB"},
		{"mapping form", "ssh:\n        gitlab: ./keys/gitlab\n        default:",
			[]api.DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "gitlab", Secret: "BUILD_SSH_KEY_GITLAB"}}, "build.ssh gitlab: the key file ./keys/gitlab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    build:\n      context: .\n      " + tc.ssh + "\n    ports: [3000]\n"
			result, err := scanCompose(t, body, "Dockerfile", "FROM node:22\n")
			if err != nil {
				t.Fatal(err)
			}
			got := composeBuildWorkload(t, result, "web").DockerfileBuild
			if got == nil || !reflect.DeepEqual(got.SSH, tc.want) {
				t.Fatalf("ssh = %+v, want %+v", got, tc.want)
			}
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
			if containsWarning(result.Warnings, "build.ssh ignored") {
				t.Fatalf("build.ssh still reported as unsupported: %q", result.Warnings)
			}
		})
	}
	for _, tc := range []struct{ name, ssh, want string }{
		{"not a list", "ssh: default", "build.ssh must be a list or a mapping"},
		{"empty id", "ssh: [\"=path\"]", "build.ssh entries must name an id"},
		{"bad id", "ssh: [\"a,b\"]", "build.ssh id"},
		{"duplicate", "ssh: [default, default]", "declared twice"},
		{"several paths for one id", "ssh:\n        github: [a, b]", "build.ssh github must map to one key path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    build:\n      context: .\n      " + tc.ssh + "\n"
			if _, err := scanCompose(t, body, "Dockerfile", "FROM node:22\n"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
