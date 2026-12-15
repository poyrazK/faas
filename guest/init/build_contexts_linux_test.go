package main

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// buildctl receives each named context (ADR-20261209090000); a local one not
// staged in this build is read from the source in place.
func TestBuildArgvNamedContexts(t *testing.T) {
	argv := strings.Join(buildArgv(api.BuildManifest{
		Framework: api.FrameworkDockerfile, BuildContext: "/build/src", Workdir: "/build/src", OutDir: "/build/out",
		DockerfileBuild: &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{
			{Name: "base", Image: "alpine:3.20"},
			{Name: "shared", Local: "libs/shared"},
		}},
	}), " ")
	for _, want := range []string{
		"--opt context:base=docker-image://alpine:3.20",
		"--local gregale-context-1=/build/src/libs/shared --opt context:shared=local:gregale-context-1",
	} {
		if !strings.Contains(argv, want) {
			t.Errorf("argv %q lacks %q", argv, want)
		}
	}
}
