package reposcan

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeBuildTimeOptions(t *testing.T) {
	for _, tc := range []struct {
		name, build string
		want        *api.DockerfileBuildOptions
		warnings    []string
	}{
		{"all options",
			`build:
      context: .
      cache_from: [ghcr.io/acme/api:buildcache, "type=registry,ref=ghcr.io/acme/api:main", "type=local,src=/tmp/c", ghcr.io/acme/api:buildcache]
      network: none
      extra_hosts: ["git.corp:203.0.113.20", "gw:host-gateway"]
      shm_size: 256m
      ulimits:
        nproc: 4096
        nofile: {soft: 1024, hard: 65536}
        memlock: -1
      labels: [org.example.team=web, "empty="]`,
			&api.DockerfileBuildOptions{
				CacheFrom:  []string{"ghcr.io/acme/api:buildcache", "ghcr.io/acme/api:main"},
				Network:    api.DockerfileBuildNetworkNone,
				ExtraHosts: []api.HostEntry{{Host: "git.corp", IP: "203.0.113.20"}},
				ShmSizeMB:  256,
				Ulimits: []api.DockerfileBuildUlimit{
					{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 1024, Hard: 65536}, {Name: "nproc", Soft: 4096, Hard: 4096},
				},
				Labels: map[string]string{"org.example.team": "web", "empty": ""},
			},
			[]string{
				"build.cache_from type=local,src=/tmp/c ignored: only registry caches are imported",
				"build.extra_hosts gw:host-gateway left out",
			}},
		{"single cache string and label mapping",
			"build: {context: ., cache_from: \"node:22\", labels: {version: 3}}",
			&api.DockerfileBuildOptions{CacheFrom: []string{"node:22"}, Labels: map[string]string{"version": "3"}},
			nil},
		{"default network is no option", "build: {context: ., network: default}", nil, nil},
		{"host network warns", "build: {context: ., network: host}", nil,
			[]string{"build.network host ignored: builds stay in their own sandbox network"}},
		{"named network warns", "build: {context: ., network: backend}", nil,
			[]string{"build.network backend ignored: Compose networks do not exist during a build"}},
		{"interpolated", "build: {context: ., shm_size: \"${SHM:-128m}\", cache_from: [\"${CACHE}\"]}",
			&api.DockerfileBuildOptions{ShmSizeMB: 128, CacheFrom: []string{"ghcr.io/acme/cache"}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    " + tc.build + "\n    ports: [8080]\n"
			result, err := scanCompose(t, body, "Dockerfile", multiStageDockerfile, ".env", "CACHE=ghcr.io/acme/cache\n")
			if err != nil {
				t.Fatal(err)
			}
			if got := composeBuildWorkload(t, result, "api").DockerfileBuild; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DockerfileBuild = %+v, want %+v", got, tc.want)
			}
			for _, want := range tc.warnings {
				if !containsWarning(result.Warnings, want) {
					t.Errorf("warnings %q lack %q", result.Warnings, want)
				}
			}
			for _, warning := range result.Warnings {
				if strings.Contains(warning, "the builder uses only") {
					t.Errorf("unexpected warning %q", warning)
				}
			}
		})
	}
}

// The scan only warned about these keys before ADR-20261208130000, so a value
// the builder cannot apply is left out with a warning; it never fails the scan.
func TestComposeBuildTimeOptionsLeaveOutInvalid(t *testing.T) {
	for _, tc := range []struct{ name, build, want string }{
		{"bad cache ref", "build: {context: ., cache_from: [\"Not A Ref\"]}", `build.cache_from Not A Ref ignored: build.cache_from "Not A Ref" is not an image reference`},
		{"unset variable cache ref", "build: {context: ., cache_from: [\"${CI_IMAGE}:cache\"]}", "build.cache_from :cache ignored"},
		{"registry without ref", "build: {context: ., cache_from: [\"type=registry\"]}", "build.cache_from type=registry ignored"},
		{"cache_from not a list", "build: {context: ., cache_from: {a: b}}", "build.cache_from ignored: it must be a list"},
		{"network not a string", "build: {context: ., network: [a]}", "build.network ignored: it must be a string"},
		{"bad shm", "build: {context: ., shm_size: lots}", "build.shm_size ignored"},
		{"shm over cap", "build: {context: ., shm_size: 2g}", "build.shm_size ignored: build.shm_size is 2048 MB"},
		{"ulimit list", "build: {context: ., ulimits: [nofile]}", "build.ulimits ignored: it must be a mapping"},
		{"ulimit missing hard", "build: {context: ., ulimits: {nofile: {soft: 1}}}", "build.ulimits ignored: nofile must set soft and hard"},
		{"unknown ulimit", "build: {context: ., ulimits: {files: 1}}", `build.ulimits ignored: build.ulimits "files" is not a ulimit`},
		{"unlimited nofile", "build: {context: ., ulimits: {nofile: -1}}", "build.ulimits ignored: build.ulimits.nofile cannot be unlimited"},
		{"bad extra host", "build: {context: ., extra_hosts: [\"bad host:1.2.3.4\"]}", "build.extra_hosts ignored"},
		{"label object", "build: {context: ., labels: {a: {b: c}}}", "build.labels ignored: a must be"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    " + tc.build + "\n    ports: [8080]\n"
			result, err := scanCompose(t, body, "Dockerfile", multiStageDockerfile)
			if err != nil {
				t.Fatalf("scan error = %v, want a warning", err)
			}
			if got := composeBuildWorkload(t, result, "api").DockerfileBuild; got != nil {
				t.Fatalf("DockerfileBuild = %+v, want the value left out", got)
			}
			if !containsWarning(result.Warnings, tc.want) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.want)
			}
		})
	}
}

func TestComposeBuildCacheFromCap(t *testing.T) {
	refs := make([]string, 0, api.DockerfileBuildCacheFromMax+1)
	for i := range api.DockerfileBuildCacheFromMax + 1 {
		refs = append(refs, "ghcr.io/acme/api:c"+strconv.Itoa(i))
	}
	body := "services:\n  api:\n    build: {context: ., cache_from: [" + strings.Join(refs, ", ") + "]}\n    ports: [8080]\n"
	result, err := scanCompose(t, body, "Dockerfile", multiStageDockerfile)
	if err != nil {
		t.Fatal(err)
	}
	if got := composeBuildWorkload(t, result, "api").DockerfileBuild; got == nil || len(got.CacheFrom) != api.DockerfileBuildCacheFromMax {
		t.Fatalf("DockerfileBuild = %+v", got)
	}
	if !containsWarning(result.Warnings, "at most 8 cache images are imported") {
		t.Fatalf("warnings = %q", result.Warnings)
	}
}
