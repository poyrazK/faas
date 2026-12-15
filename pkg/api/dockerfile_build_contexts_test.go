package api_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDockerfileBuildContextsValidate(t *testing.T) {
	t.Parallel()
	ok := []api.DockerfileBuildContext{
		{Name: "base", Image: "alpine:3.20"},
		{Name: "docs", URL: "https://github.com/acme/docs.git#main:site"},
		{Name: "shared", Local: "libs/shared"},
	}
	cases := []struct {
		name     string
		contexts []api.DockerfileBuildContext
		wantErr  string
	}{
		{name: "valid", contexts: ok},
		{name: "whole source", contexts: []api.DockerfileBuildContext{{Name: "root", Local: "."}}},
		{name: "image name with tag", contexts: []api.DockerfileBuildContext{{Name: "alpine:3.20", Image: "alpine:3.21"}}},
		{name: "uppercase name", contexts: []api.DockerfileBuildContext{{Name: "Shared", Local: "libs"}}, wantErr: "lowercase image name"},
		{name: "name with equals", contexts: []api.DockerfileBuildContext{{Name: "a=b", Local: "libs"}}, wantErr: "lowercase image name"},
		{name: "no source", contexts: []api.DockerfileBuildContext{{Name: "a"}}, wantErr: "exactly one source"},
		{name: "two sources", contexts: []api.DockerfileBuildContext{{Name: "a", Local: "libs", Image: "alpine"}}, wantErr: "exactly one source"},
		{name: "escaping path", contexts: []api.DockerfileBuildContext{{Name: "a", Local: "../other"}}, wantErr: "inside the source"},
		{name: "absolute path", contexts: []api.DockerfileBuildContext{{Name: "a", Local: "/etc"}}, wantErr: "inside the source"},
		{name: "unclean path", contexts: []api.DockerfileBuildContext{{Name: "a", Local: "libs/../x"}}, wantErr: "inside the source"},
		{name: "reserved path", contexts: []api.DockerfileBuildContext{{Name: "a", Local: api.DockerfileBuildContextsDir + "/0"}}, wantErr: "reserved"},
		{name: "bad image", contexts: []api.DockerfileBuildContext{{Name: "a", Image: "Alpine,x"}}, wantErr: "not an image reference"},
		{name: "http url", contexts: []api.DockerfileBuildContext{{Name: "a", URL: "http://example.com/x.tar.gz"}}, wantErr: "https://"},
		{name: "url credentials", contexts: []api.DockerfileBuildContext{{Name: "a", URL: "https://user:token@example.com/x.git"}}, wantErr: "credentials"},
		{name: "url with space", contexts: []api.DockerfileBuildContext{{Name: "a", URL: "https://example.com/a b"}}, wantErr: "without spaces"},
		{name: "unsorted", contexts: []api.DockerfileBuildContext{ok[2], ok[0]}, wantErr: "sorted"},
		{name: "duplicate", contexts: []api.DockerfileBuildContext{ok[0], ok[0]}, wantErr: "sorted"},
		{name: "too many", contexts: manyContexts(api.DockerfileBuildContextsMax + 1), wantErr: "the limit is"},
		{name: "service", contexts: []api.DockerfileBuildContext{{Name: "base", Service: "base_image"}}},
		{name: "service and image", contexts: []api.DockerfileBuildContext{{Name: "base", Service: "base", Image: "alpine"}}, wantErr: "exactly one source"},
		{name: "bad service", contexts: []api.DockerfileBuildContext{{Name: "base", Service: "a/b"}}, wantErr: "not a service name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := (&api.DockerfileBuildOptions{Contexts: tc.contexts}).Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func manyContexts(n int) []api.DockerfileBuildContext {
	out := make([]api.DockerfileBuildContext, n)
	for i := range out {
		out[i] = api.DockerfileBuildContext{Name: "c" + string(rune('a'+i)), Local: "libs"}
	}
	return out
}

func TestDockerfileBuildContextsArgs(t *testing.T) {
	t.Parallel()
	options := &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{
		{Name: "base", Image: "alpine:3.20"},
		{Name: "docs", URL: "https://github.com/acme/docs.git#main"},
		{Name: "shared", Local: "libs/shared"},
	}}
	got := options.ContextBuildKitArgs(func(i int, c api.DockerfileBuildContext) string { return "/ctx/" + c.Local }, nil)
	want := []string{
		"--opt", "context:base=docker-image://alpine:3.20",
		"--opt", "context:docs=https://github.com/acme/docs.git#main",
		"--local", "gregale-context-2=/ctx/libs/shared", "--opt", "context:shared=local:gregale-context-2",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ContextBuildKitArgs() = %q, want %q", got, want)
	}
	if dirs := options.LocalContextDirs(); !slices.Equal(dirs, []string{"", "", "libs/shared"}) {
		t.Fatalf("LocalContextDirs() = %q", dirs)
	}
	if dirs := (&api.DockerfileBuildOptions{Contexts: options.Contexts[:2]}).LocalContextDirs(); dirs != nil {
		t.Fatalf("LocalContextDirs() without a local context = %q, want nil", dirs)
	}
	options.CacheFrom = []string{"node:22"}
	if repos := options.RegistryRepositories(); !slices.Equal(repos, []string{"docker.io/library/node", "docker.io/library/alpine"}) {
		t.Fatalf("RegistryRepositories() = %q", repos)
	}
	if clone := options.Clone(); !slices.Equal(clone.Contexts, options.Contexts) || options.IsZero() {
		t.Fatalf("Clone() or IsZero() dropped the contexts")
	}
}

// A service:<name> context (ADR-20261209221722) reads the OCI layout builderd
// staged for it; ExportImage stays with builderd.
func TestDockerfileBuildServiceContexts(t *testing.T) {
	t.Parallel()
	options := &api.DockerfileBuildOptions{Contexts: []api.DockerfileBuildContext{
		{Name: "base", Service: "base"},
		{Name: "tools", Image: "alpine:3.20"},
	}}
	got := options.ContextBuildKitArgs(nil, func(i int, c api.DockerfileBuildContext) (string, string) {
		return "/layouts/" + c.Service, "sha256:abc"
	})
	want := []string{
		"--oci-layout", "gregale-context-0=/layouts/base", "--opt", "context:base=oci-layout://gregale-context-0@sha256:abc",
		"--opt", "context:tools=docker-image://alpine:3.20",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ContextBuildKitArgs() = %q, want %q", got, want)
	}
	if names := options.ServiceContexts(); !slices.Equal(names, []string{"base"}) {
		t.Fatalf("ServiceContexts() = %q", names)
	}
	if repos := options.RegistryRepositories(); !slices.Equal(repos, []string{"docker.io/library/alpine"}) {
		t.Fatalf("RegistryRepositories() = %q", repos)
	}
	if got := api.DockerfileBuildServiceContextArchive(3); got != "/build/service-contexts/3.tar" {
		t.Fatalf("DockerfileBuildServiceContextArchive(3) = %q", got)
	}

	exported := &api.DockerfileBuildOptions{ExportImage: true}
	if exported.IsZero() || exported.SHA256() == "" {
		t.Fatal("ExportImage alone must count as a build option")
	}
	if guest := exported.ForGuest(); guest != nil {
		t.Fatalf("ForGuest() = %+v, want nil", guest)
	}
	exported.Target = "prod"
	if guest := exported.ForGuest(); guest == nil || guest.ExportImage || guest.Target != "prod" || !exported.ExportImage {
		t.Fatalf("ForGuest() = %+v, original %+v", guest, exported)
	}
	if guest := options.ForGuest(); guest != options {
		t.Fatal("ForGuest() copied options without ExportImage")
	}
}
