package builderd

import (
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// The Auth template is the Dockerfile slice 3 moved onto a runner base
// (ADR-20261206194000 amendment 2); a parser gap must not quietly leave it
// self-contained.
func TestAuthTemplateClaimsTheNode24RunnerBase(t *testing.T) {
	dockerfile, err := os.ReadFile("../../cmd/gregale/templates/auth/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	ref := "registry.example/runner-node24@sha256:" + strings.Repeat("e", 64)
	got, err := selectDockerfileRunnerBase(state.App{Type: state.AppTypeApp}, FrameworkDocker, string(dockerfile), runnerBaseEnv(map[string]string{"FAAS_DEPLOY_BASE_REF_NODE24": ref}))
	if err != nil {
		t.Fatal(err)
	}
	if got != (dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE24", Runtime: "node24", Ref: ref, Claimed: true}) {
		t.Fatalf("Auth template runner base = %+v", got)
	}
}
