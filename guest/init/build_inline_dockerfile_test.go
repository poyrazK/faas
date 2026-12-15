//go:build linux

// adr: 20261207190000
package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// flagValues returns the values of every flag in argv.
func flagValues(argv []string, flag string) []string {
	var values []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == flag {
			values = append(values, argv[i+1])
		}
	}
	return values
}

func TestBuildInlineDockerfileArgv(t *testing.T) {
	base := api.BuildManifest{Framework: api.FrameworkDockerfile, Workdir: "/build/src", OutDir: "/build/out", DockerfilePath: "docker/Dockerfile.prod"}
	plain := buildArgv(base)
	if got := flagValues(plain, "--local"); !slices.Contains(got, "dockerfile=/build/src") {
		t.Fatalf("--local = %q, want the source's Dockerfile directory", got)
	}
	if !slices.Contains(flagValues(plain, "--opt"), "filename=docker/Dockerfile.prod") {
		t.Fatalf("source build lost its Dockerfile path: %q", plain)
	}

	inline := base
	inline.DockerfileBuild = &api.DockerfileBuildOptions{Inline: "FROM alpine\n"}
	argv := buildArgv(inline)
	locals := flagValues(argv, "--local")
	if !slices.Contains(locals, "dockerfile="+buildInlineDockerfileDir) || !slices.Contains(locals, "context="+manifestBuildContext(inline)) {
		t.Fatalf("--local = %q, want the inline Dockerfile with the source context", locals)
	}
	for _, opt := range flagValues(argv, "--opt") {
		if opt == "filename=docker/Dockerfile.prod" {
			t.Fatalf("inline build still names the source Dockerfile: %q", argv)
		}
	}
}

func TestWriteInlineDockerfile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inline")
	if err := writeInlineDockerfile(api.BuildManifest{}, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("a build without an inline Dockerfile staged %s (err %v)", dir, err)
	}
	m := api.BuildManifest{DockerfileBuild: &api.DockerfileBuildOptions{Inline: "FROM alpine\nRUN true\n"}}
	if err := writeInlineDockerfile(m, dir); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "Dockerfile"))
	if err != nil || string(got) != m.DockerfileBuild.Inline {
		t.Fatalf("Dockerfile = %q (err %v), want %q", got, err, m.DockerfileBuild.Inline)
	}
}
