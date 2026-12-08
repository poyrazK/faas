package reposcan

import (
	"reflect"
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

func TestComposeBuildTimeOptionsRejectInvalid(t *testing.T) {
	for _, tc := range []struct{ name, build, want string }{
		{"bad cache ref", "build: {context: ., cache_from: [\"Not A Ref\"]}", "build.cache_from"},
		{"network not a string", "build: {context: ., network: [a]}", "build.network must be a string"},
		{"bad shm", "build: {context: ., shm_size: lots}", "build.shm_size"},
		{"shm over cap", "build: {context: ., shm_size: 2g}", "build.shm_size is 2048 MB"},
		{"ulimit list", "build: {context: ., ulimits: [nofile]}", "build.ulimits must be a mapping"},
		{"ulimit missing hard", "build: {context: ., ulimits: {nofile: {soft: 1}}}", "must set soft and hard"},
		{"unknown ulimit", "build: {context: ., ulimits: {files: 1}}", `build.ulimits "files" is not a ulimit`},
		{"bad extra host", "build: {context: ., extra_hosts: [\"bad host:1.2.3.4\"]}", "build.extra_hosts"},
		{"label object", "build: {context: ., labels: {a: {b: c}}}", "build.labels.a must be"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  api:\n    " + tc.build + "\n    ports: [8080]\n"
			_, err := scanCompose(t, body, "Dockerfile", multiStageDockerfile)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("scan error = %v, want %q", err, tc.want)
			}
		})
	}
}
