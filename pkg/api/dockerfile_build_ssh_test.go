// adr: 20261207173000
package api

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestDockerfileBuildSSHSecret(t *testing.T) {
	for id, want := range map[string]string{
		"default":   "BUILD_SSH_KEY",
		"github":    "BUILD_SSH_KEY_GITHUB",
		"gh.deploy": "BUILD_SSH_KEY_GH_DEPLOY",
		"my-key_2":  "BUILD_SSH_KEY_MY_KEY_2",
	} {
		if got := DockerfileBuildSSHSecret(id); got != want {
			t.Errorf("DockerfileBuildSSHSecret(%q) = %q, want %q", id, got, want)
		}
		if problem := ValidateSecretKey(DockerfileBuildSSHSecret(id)); problem != nil {
			t.Errorf("%q maps to an invalid secret name: %s", id, problem.Detail)
		}
	}
}

func TestDockerfileBuildSSHValidate(t *testing.T) {
	many := make([]DockerfileBuildSSH, DockerfileBuildSSHMax+1)
	for i := range many {
		many[i] = DockerfileBuildSSH{ID: fmt.Sprintf("k%d", i), Secret: "BUILD_SSH_KEY"}
	}
	for _, tc := range []struct {
		name string
		ssh  []DockerfileBuildSSH
		want string
	}{
		{"valid", []DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "github", Secret: "BUILD_SSH_KEY_GITHUB"}}, ""},
		{"bad id", []DockerfileBuildSSH{{ID: "a,b", Secret: "BUILD_SSH_KEY"}}, "build.ssh id"},
		{"duplicate", []DockerfileBuildSSH{{ID: "x", Secret: "A"}, {ID: "x", Secret: "B"}}, "declared twice"},
		{"bad secret", []DockerfileBuildSSH{{ID: "x", Secret: "not valid"}}, "names app secret"},
		{"too many", many, "the limit is 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := (&DockerfileBuildOptions{SSH: tc.ssh}).Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestDockerfileBuildOptionsWithSSH(t *testing.T) {
	o := &DockerfileBuildOptions{
		Secrets: []DockerfileBuildSecret{{ID: "npm", Secret: "NPM_TOKEN"}, {ID: "key", Secret: "BUILD_SSH_KEY"}},
		SSH:     []DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "gh", Secret: "BUILD_SSH_KEY_GH"}},
	}
	if o.IsZero() || (&DockerfileBuildOptions{SSH: o.SSH}).IsZero() {
		t.Fatal("options with SSH keys are zero")
	}
	if got, want := o.SecretNames(), []string{"NPM_TOKEN", "BUILD_SSH_KEY", "BUILD_SSH_KEY_GH"}; !slices.Equal(got, want) {
		t.Fatalf("SecretNames = %q, want %q", got, want)
	}
	clone := o.Clone()
	clone.SSH[0].ID = "edited"
	if o.SSH[0].ID != "default" {
		t.Fatal("clone shares SSH entries")
	}
	// The guest acknowledgement covers the SSH ids, so an older guest that
	// drops them fails closed.
	if o.SHA256() == (&DockerfileBuildOptions{Secrets: o.Secrets}).SHA256() {
		t.Fatal("SSH ids do not change the build options hash")
	}
}
