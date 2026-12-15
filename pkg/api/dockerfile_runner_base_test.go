package api

import (
	"strings"
	"testing"
)

func TestDockerfileBuildArgsRefuseRunnerBaseNames(t *testing.T) {
	for _, name := range []string{"GREGALE_RUNNER_NODE22", "gregale_runner_node24", "GREGALE_RUNNER_"} {
		err := (&DockerfileBuildOptions{Args: map[string]string{name: "x"}}).Validate()
		if err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatalf("build arg %s: err = %v, want reserved", name, err)
		}
	}
	if err := (&DockerfileBuildOptions{Args: map[string]string{"GREGALE_RUNNERS": "x", "NODE_ENV": "production"}}).Validate(); err != nil {
		t.Fatalf("ordinary build args refused: %v", err)
	}
	if got := DockerfileRunnerBaseArg("python313"); got != "GREGALE_RUNNER_PYTHON313" {
		t.Fatalf("DockerfileRunnerBaseArg = %q", got)
	}
}
