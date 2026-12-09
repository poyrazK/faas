package reposcan

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeBuildContexts(t *testing.T) {
	for _, tc := range []struct {
		name, build string
		want        []api.DockerfileBuildContext
		warnings    []string
	}{
		{"map form",
			`build:
      context: ./web
      additional_contexts:
        shared: ../libs/shared
        root: ..
        base: docker-image://alpine:3.20
        docs: "https://github.com/acme/docs.git#main:site"
        outside: ../../other-repo
        db: service:db
        private: git@github.com:acme/x.git
        missing: ../libs/nope
        absolute: /srv/shared
        Upper: ../libs/shared`,
			[]api.DockerfileBuildContext{
				{Name: "base", Image: "alpine:3.20"},
				{Name: "docs", URL: "https://github.com/acme/docs.git#main:site"},
				{Name: "root", Local: "."},
				{Name: "shared", Local: "libs/shared"},
			},
			[]string{
				`build.additional_contexts.outside ignored: "../../other-repo" is outside the uploaded project or repository`,
				"build.additional_contexts.db ignored: another service's image (service:) is not supported yet",
				`build.additional_contexts.private ignored: "git@github.com:acme/x.git" is not supported`,
				`build.additional_contexts.missing ignored: "../libs/nope" is not a directory in the source`,
				`build.additional_contexts.absolute ignored: "/srv/shared" is outside the uploaded source`,
				"build.additional_contexts.Upper ignored: build.additional_contexts name \"Upper\" must be a lowercase image name",
			}},
		{"list form",
			"build: {context: ./web, additional_contexts: [\"shared=../libs/shared\", \"broken\"]}",
			[]api.DockerfileBuildContext{{Name: "shared", Local: "libs/shared"}},
			[]string{`build.additional_contexts entry "broken" ignored: write name=source`}},
		{"not a collection", "build: {context: ./web, additional_contexts: shared}", nil,
			[]string{"build.additional_contexts ignored: write a mapping of name: source or a list of name=source"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    " + tc.build + "\n    ports: [8080]\n"
			result, err := scanCompose(t, body, "web/Dockerfile", "FROM scratch\nCOPY --from=shared . /shared\n",
				"libs/shared/lib.txt", "x", "other/readme", "x")
			if err != nil {
				t.Fatal(err)
			}
			var got []api.DockerfileBuildContext
			if build := composeBuildWorkload(t, result, "api").DockerfileBuild; build != nil {
				got = build.Contexts
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Contexts = %+v, want %+v", got, tc.want)
			}
			for _, want := range tc.warnings {
				if !containsWarning(result.Warnings, want) {
					t.Errorf("warnings %q lack %q", result.Warnings, want)
				}
			}
		})
	}
}

func TestComposeBuildContextsCap(t *testing.T) {
	build := "build:\n      context: ./web\n      additional_contexts:\n"
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		build += "        " + name + ": docker-image://alpine:3.20\n"
	}
	result, err := scanCompose(t, "services:\n  api:\n    "+build+"    ports: [8080]\n", "web/Dockerfile", "FROM scratch\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := composeBuildWorkload(t, result, "api").DockerfileBuild.Contexts; len(got) != api.DockerfileBuildContextsMax {
		t.Fatalf("kept %d contexts, want %d", len(got), api.DockerfileBuildContextsMax)
	}
	if !containsWarning(result.Warnings, "build.additional_contexts.i ignored: a build takes at most 8 contexts") {
		t.Fatalf("warnings %q lack the cap", result.Warnings)
	}
}
