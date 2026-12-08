package api_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestDockerfileBuildTimeOptionsValidate(t *testing.T) {
	tests := []struct {
		name    string
		options api.DockerfileBuildOptions
		wantErr string
	}{
		{name: "all valid", options: api.DockerfileBuildOptions{
			CacheFrom:  []string{"ghcr.io/acme/api:buildcache", "node:22"},
			Network:    api.DockerfileBuildNetworkNone,
			ExtraHosts: []api.HostEntry{{Host: "git.corp", IP: "203.0.113.20"}},
			ShmSizeMB:  256,
			Ulimits:    []api.DockerfileBuildUlimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 1024, Hard: 65536}},
			Labels:     map[string]string{"org.opencontainers.image.source": "https://github.com/acme/api"},
		}},
		{name: "cache ref with comma", options: api.DockerfileBuildOptions{CacheFrom: []string{"a,b"}}, wantErr: "not an image reference"},
		{name: "cache ref uppercase repo", options: api.DockerfileBuildOptions{CacheFrom: []string{"ghcr.io/Acme/api"}}, wantErr: "not an image reference"},
		{name: "too many caches", options: api.DockerfileBuildOptions{CacheFrom: slices.Repeat([]string{"node:22"}, api.DockerfileBuildCacheFromMax+1)}, wantErr: "the limit is"},
		{name: "host network", options: api.DockerfileBuildOptions{Network: "host"}, wantErr: "not supported"},
		{name: "bad host", options: api.DockerfileBuildOptions{ExtraHosts: []api.HostEntry{{Host: "a b", IP: "1.2.3.4"}}}, wantErr: "build.extra_hosts"},
		{name: "shm too big", options: api.DockerfileBuildOptions{ShmSizeMB: api.DockerfileBuildShmSizeMaxMB + 1}, wantErr: "build.shm_size"},
		{name: "unknown ulimit", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "as", Soft: 1, Hard: 1}}}, wantErr: "not a ulimit"},
		{name: "soft above hard", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "nofile", Soft: 10, Hard: 5}}}, wantErr: "above its hard limit"},
		{name: "soft unlimited hard bounded", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "nproc", Soft: -1, Hard: 5}}}, wantErr: "above its hard limit"},
		{name: "unlimited nofile", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "nofile", Soft: -1, Hard: -1}}}, wantErr: "nofile cannot be unlimited"},
		{name: "ulimit below -1", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "nofile", Soft: -2, Hard: -2}}}, wantErr: "-1 (unlimited) or more"},
		{name: "ulimits unsorted", options: api.DockerfileBuildOptions{Ulimits: []api.DockerfileBuildUlimit{{Name: "nproc", Soft: 1, Hard: 1}, {Name: "nofile", Soft: 1, Hard: 1}}}, wantErr: "sorted"},
		{name: "label key with =", options: api.DockerfileBuildOptions{Labels: map[string]string{"a=b": "c"}}, wantErr: "build.labels key"},
		{name: "label value NUL", options: api.DockerfileBuildOptions{Labels: map[string]string{"a": "b\x00"}}, wantErr: "without NUL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.options.Validate()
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

func TestDockerfileBuildKitArgs(t *testing.T) {
	options := &api.DockerfileBuildOptions{
		CacheFrom:  []string{"ghcr.io/acme/api:buildcache"},
		Network:    api.DockerfileBuildNetworkNone,
		ExtraHosts: []api.HostEntry{{Host: "git.corp", IP: "203.0.113.20"}, {Host: "v6.corp", IP: "2001:db8::5"}},
		ShmSizeMB:  256,
		Ulimits:    []api.DockerfileBuildUlimit{{Name: "memlock", Soft: -1, Hard: -1}, {Name: "nofile", Soft: 1024, Hard: 65536}},
		Labels:     map[string]string{"b": "2", "a": "x,y"},
	}
	want := []string{
		"--import-cache", "type=registry,ref=ghcr.io/acme/api:buildcache",
		"--opt", "force-network-mode=none",
		"--opt", "add-hosts=git.corp=203.0.113.20,v6.corp=2001:db8::5",
		"--opt", "shm-size=268435456",
		"--opt", "ulimit=memlock=-1:-1,nofile=1024:65536",
		"--opt", "label:a=x,y",
		"--opt", "label:b=2",
	}
	if got := options.BuildKitArgs(); !slices.Equal(got, want) {
		t.Fatalf("BuildKitArgs() =\n%q\nwant\n%q", got, want)
	}
	if got := (*api.DockerfileBuildOptions)(nil).BuildKitArgs(); got != nil {
		t.Fatalf("nil options = %q", got)
	}
	if got := (&api.DockerfileBuildOptions{Args: map[string]string{"A": "1"}}).BuildKitArgs(); got != nil {
		t.Fatalf("args-only options = %q", got)
	}
}

func TestDockerfileBuildTimeOptionsHashAndCopy(t *testing.T) {
	legacy := &api.DockerfileBuildOptions{Args: map[string]string{"A": "1"}, Target: "runtime"}
	// Unset options must not change an existing app's hash (no spurious diff).
	if got, want := legacy.SHA256(), (&api.DockerfileBuildOptions{Args: map[string]string{"A": "1"}, Target: "runtime", Labels: map[string]string{}}).SHA256(); got != want {
		t.Fatalf("empty labels changed the hash: %s != %s", got, want)
	}
	withShm := legacy.Clone()
	withShm.ShmSizeMB = 64
	if withShm.SHA256() == legacy.SHA256() {
		t.Fatal("shm_size does not change the hash")
	}
	if (&api.DockerfileBuildOptions{Network: api.DockerfileBuildNetworkNone}).IsZero() {
		t.Fatal("network-only options are zero")
	}
	full := &api.DockerfileBuildOptions{
		CacheFrom: []string{"node:22"}, ExtraHosts: []api.HostEntry{{Host: "a", IP: "1.2.3.4"}},
		Ulimits: []api.DockerfileBuildUlimit{{Name: "nofile", Soft: 1, Hard: 1}}, Labels: map[string]string{"a": "b"},
	}
	clone := full.Clone()
	clone.CacheFrom[0], clone.ExtraHosts[0].IP, clone.Ulimits[0].Soft, clone.Labels["a"] = "x", "x", 9, "x"
	if full.CacheFrom[0] != "node:22" || full.ExtraHosts[0].IP != "1.2.3.4" || full.Ulimits[0].Soft != 1 || full.Labels["a"] != "b" {
		t.Fatalf("Clone shares state: %+v", full)
	}
	if got := (&api.DockerfileBuildOptions{CacheFrom: []string{"node:22", "docker.io/library/node:20", "ghcr.io/acme/api:c"}}).CacheFromRepositories(); !slices.Equal(got, []string{"docker.io/library/node", "ghcr.io/acme/api"}) {
		t.Fatalf("CacheFromRepositories() = %q", got)
	}
}
