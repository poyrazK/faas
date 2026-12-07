// adr: 20261207190000
package reposcan

import (
	"strings"
	"testing"
)

func TestComposeDockerfileInline(t *testing.T) {
	body := "services:\n  web:\n    build:\n      dockerfile_inline: |\n        FROM node:22 AS base\n        RUN echo $$HOME\n      target: base\n    ports: [3000]\n"
	// A package.json would make the context a Railpack build; the inline
	// Dockerfile wins, as it does under docker compose.
	result, err := scanCompose(t, body, "package.json", `{"name":"web"}`)
	if err != nil {
		t.Fatal(err)
	}
	web := composeBuildWorkload(t, result, "web")
	got := web.DockerfileBuild
	if got == nil || got.Inline != "FROM node:22 AS base\nRUN echo $HOME\n" || got.Target != "base" {
		t.Fatalf("options = %+v", got)
	}
	if web.Dockerfile != "" {
		t.Fatalf("Dockerfile = %q; an inline build names no source file", web.Dockerfile)
	}
	for _, warning := range result.Warnings {
		if strings.Contains(warning, "dockerfile_inline") || strings.Contains(warning, "Railpack") {
			t.Fatalf("unexpected warning %q", warning)
		}
	}

	for _, tc := range []struct{ name, build, want string }{
		{"with a dockerfile", "dockerfile: Dockerfile\n      dockerfile_inline: FROM alpine", "set build.dockerfile or build.dockerfile_inline, not both"},
		{"not text", "dockerfile_inline: [FROM alpine]", "build.dockerfile_inline must be the Dockerfile's text"},
		{"blank", "dockerfile_inline: \"  \"", "build.dockerfile_inline must be the Dockerfile's text"},
		{"unknown target", "dockerfile_inline: FROM alpine\n      target: base", "build.target \"base\" is not a stage in build.dockerfile_inline"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    build:\n      " + tc.build + "\n"
			if _, err := scanCompose(t, body, "Dockerfile", "FROM node:22\n"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
