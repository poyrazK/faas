package reposcan

import (
	"reflect"
	"strings"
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

// adr: 20261209221722 — service:<name> reads an image-backed service's image;
// unknown names and self-references refuse the scan.
func TestComposeBuildContextsService(t *testing.T) {
	services := `
  tools:
    image: ghcr.io/acme/tools:${TOOLS_TAG:-1.4}
  worker:
    build: ./worker
  later:
    image: alpine:3.20
    profiles: [extra]
`
	for _, tc := range []struct {
		name, source string
		want         []api.DockerfileBuildContext
		warning, err string
	}{
		{"image service", "service:tools", []api.DockerfileBuildContext{{Name: "ctx", Image: "ghcr.io/acme/tools:1.4"}}, "", ""},
		{"built service", "service:worker", []api.DockerfileBuildContext{{Name: "ctx", Service: "worker"}}, "", ""},
		{"unknown service", "service:nope", nil, "", "service:nope names no active service of this project"},
		{"inactive profile", "service:later", nil, "", "service:later names no active service of this project"},
		{"itself", "service:api", nil, "", "service:api is this service"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    build:\n      context: ./web\n      additional_contexts:\n        ctx: " + tc.source + "\n    ports: [8080]\n" + services
			result, err := scanCompose(t, body, "web/Dockerfile", "FROM scratch\n", "worker/Dockerfile", "FROM scratch\n")
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("scan error = %v, want %q", err, tc.err)
				}
				return
			}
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
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
			// The service whose built image another build reads keeps it.
			worker := composeBuildWorkload(t, result, "worker").DockerfileBuild
			if exported := worker != nil && worker.ExportImage; exported != (tc.source == "service:worker") {
				t.Fatalf("worker ExportImage = %v", exported)
			}
		})
	}
}

// adr: 20261209221722 — two built services reading each other's image form a
// cycle the plan refuses.
func TestComposeBuildContextsServiceCycle(t *testing.T) {
	body := `services:
  api:
    build:
      context: ./web
      additional_contexts:
        base: service:worker
    ports: [8080]
  worker:
    build:
      context: ./worker
      additional_contexts:
        app: service:api
`
	result, err := scanCompose(t, body, "web/Dockerfile", "FROM scratch\n", "worker/Dockerfile", "FROM scratch\n")
	if err != nil {
		t.Fatal(err)
	}
	reasons := DependencyValidationReasons(result.Workloads, result.Managed)
	if len(reasons) != 1 || !strings.Contains(reasons[0], "dependency cycle") {
		t.Fatalf("DependencyValidationReasons = %q, want a cycle", reasons)
	}
}

// adr: 20261209221722 amendment 2 — a referenced built service that never
// serves is built only; anything that makes it run keeps it a workload.
func TestComposeBuildContextsBaseOnly(t *testing.T) {
	for _, tc := range []struct {
		name, base, extra string
		buildOnly         bool
	}{
		{"bare base", "", "", true},
		{"ports", "    ports: [9000]\n", "", false},
		{"expose", "    expose: [9000]\n", "", false},
		{"command", "    command: [\"run\"]\n", "", false},
		{"entrypoint", "    entrypoint: [\"node\", \"queue.js\"]\n", "", false},
		{"healthcheck", "    healthcheck:\n      test: [\"CMD\", \"true\"]\n", "", false},
		{"depended on", "", "    depends_on: [base]\n", false},
		{"scaled to zero", "    ports: [9000]\n    deploy:\n      replicas: 0\n", "", true},
		{"scale 0", "    command: [\"run\"]\n    scale: 0\n", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    build:\n      context: ./web\n      additional_contexts:\n        base: service:base\n    ports: [8080]\n" +
				"  base:\n    build: ./base\n" + tc.base + "  other:\n    image: alpine:3.20\n" + tc.extra
			result, err := scanCompose(t, body, "web/Dockerfile", "FROM base\n", "base/Dockerfile", "FROM scratch\n")
			if err != nil {
				t.Fatal(err)
			}
			base := composeBuildWorkload(t, result, "base").DockerfileBuild
			if base == nil || !base.ExportImage || base.BuildOnly != tc.buildOnly {
				t.Fatalf("base options = %+v, want ExportImage and BuildOnly=%v", base, tc.buildOnly)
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
