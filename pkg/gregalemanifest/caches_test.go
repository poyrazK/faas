package gregalemanifest

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCachesParseAndValidate(t *testing.T) {
	cases := []struct {
		name, yaml, wantErr string
	}{
		{name: "bare", yaml: "caches:\n  - cache: sessions\n"},
		{name: "create true", yaml: "caches:\n  - cache: sessions\n    create: true\n"},
		{name: "create object", yaml: "caches:\n  - cache: sessions\n    env: CACHE_URL\n    create:\n      memory: 256\n      eviction_policy: allkeys-lfu\n      idle_timeout: 3600\n"},
		{name: "two apps one cache", yaml: "caches:\n  - cache: sessions\n    app: web\n    create: true\n  - cache: sessions\n    app: worker\n"},
		{name: "create false", yaml: "caches:\n  - cache: sessions\n    create: false\n", wantErr: "cache create must be true or an object"},
		{name: "unknown create key", yaml: "caches:\n  - cache: sessions\n    create:\n      size: 128\n", wantErr: "size"},
		{name: "bad name", yaml: "caches:\n  - cache: Sessions_1\n", wantErr: "must be a cache name"},
		{name: "memory step", yaml: "caches:\n  - cache: sessions\n    create:\n      memory: 100\n", wantErr: "multiple of 32"},
		{name: "memory max", yaml: "caches:\n  - cache: sessions\n    create:\n      memory: 1024\n", wantErr: "multiple of 32"},
		{name: "policy", yaml: "caches:\n  - cache: sessions\n    create:\n      eviction_policy: lru\n", wantErr: "eviction_policy"},
		{name: "idle", yaml: "caches:\n  - cache: sessions\n    create:\n      idle_timeout: 10\n", wantErr: "idle_timeout"},
		{name: "system variable", yaml: "caches:\n  - cache: sessions\n    env: PATH\n", wantErr: "system or platform variable"},
		{name: "same variable twice", yaml: "caches:\n  - cache: alpha\n  - cache: beta\n", wantErr: "already sets REDIS_URL"},
		{name: "same cache twice", yaml: "caches:\n  - cache: alpha\n  - cache: alpha\n    env: OTHER_URL\n", wantErr: "listed twice"},
		{name: "unscoped entry overlaps a named one", yaml: "caches:\n  - cache: alpha\n  - cache: alpha\n    app: web\n    env: OTHER_URL\n", wantErr: "listed twice"},
		{name: "unscoped variable overlaps a named one", yaml: "caches:\n  - cache: alpha\n    app: web\n  - cache: beta\n", wantErr: "already sets REDIS_URL"},
		{name: "create twice", yaml: "caches:\n  - cache: alpha\n    app: web\n    create: true\n  - cache: alpha\n    app: worker\n    create: true\n", wantErr: "declare create once"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseBytes([]byte(tc.yaml))
			if err == nil {
				err = m.Validate()
			}
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestCachesFor(t *testing.T) {
	m := &Manifest{Caches: []CacheDependency{{Cache: "shared"}, {Cache: "web-only", App: "web"}, {Cache: "worker-only", App: "worker"}}}
	var got []string
	for _, dependency := range m.CachesFor("web") {
		got = append(got, dependency.Cache)
	}
	if strings.Join(got, ",") != "shared,web-only" {
		t.Fatalf("CachesFor(web) = %v", got)
	}
	if key := (CacheDependency{Cache: "a"}).EffectiveEnvironmentKey(); key != "REDIS_URL" {
		t.Fatalf("default env = %s", key)
	}
	request := CacheCreate{MemoryMB: 64, EvictionPolicy: " noeviction "}.Request(" a ")
	if request.Name != "a" || request.MemoryMB != 64 || request.EvictionPolicy != "noeviction" {
		t.Fatalf("Request = %+v", request)
	}
}

// Default settings are written as `create: true`, which reads back.
func TestCacheCreateMarshal(t *testing.T) {
	for _, tc := range []struct {
		create CacheCreate
		want   string
	}{
		{CacheCreate{}, "create: true"},
		{CacheCreate{MemoryMB: 256}, "memory: 256"},
	} {
		out, err := yaml.Marshal(CacheDependency{Cache: "sessions", Create: &tc.create})
		if err != nil || !strings.Contains(string(out), tc.want) {
			t.Fatalf("marshal %+v = %q, %v; want %q", tc.create, out, err, tc.want)
		}
		m, err := ParseBytes(append([]byte("caches:\n  - "), []byte(strings.ReplaceAll(string(out), "\n", "\n    "))...))
		if err != nil || len(m.Caches) != 1 || m.Caches[0].Create == nil || *m.Caches[0].Create != tc.create {
			t.Fatalf("round trip %q = %+v, %v", out, m, err)
		}
	}
}
