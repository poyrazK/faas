package main_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// fakeRedisManifestClient records what a deploy does to caches.
type fakeRedisManifestClient struct {
	caches    []api.RedisCache
	listed    error
	createErr error
	// oldAPID refuses `source` as an unknown field, like an apid from
	// before binding sources.
	oldAPID bool
	calls   []string
}

func (f *fakeRedisManifestClient) ListRedisCaches(context.Context) (api.ListRedisCachesResponse, error) {
	f.calls = append(f.calls, "list")
	return api.ListRedisCachesResponse{Caches: f.caches}, f.listed
}

func (f *fakeRedisManifestClient) CreateRedisCache(_ context.Context, req api.CreateRedisCacheRequest) (api.RedisCache, error) {
	f.calls = append(f.calls, "create "+req.Name)
	if f.createErr != nil {
		return api.RedisCache{}, f.createErr
	}
	memory := req.MemoryMB
	if memory == 0 {
		memory = api.ManagedValkeyDefaultMemoryMB
	}
	return api.RedisCache{Name: req.Name, MemoryMB: memory}, nil
}

func (f *fakeRedisManifestClient) BindRedisCache(_ context.Context, name string, req api.BindRedisCacheRequest) (api.RedisCacheBinding, error) {
	f.calls = append(f.calls, "bind "+name+" "+req.App+" "+req.EnvKey+" "+req.Source)
	if f.oldAPID && req.Source != "" {
		return api.RedisCacheBinding{}, &main.APIError{Problem: api.Problem{Status: 400, Code: "validation_failed", Detail: `json: unknown field "source"`}}
	}
	return api.RedisCacheBinding{Cache: name, App: req.App, EnvKey: req.EnvKey}, nil
}

func (f *fakeRedisManifestClient) UnbindRedisCacheUnsetEnv(_ context.Context, name, app string) (api.RedisCacheUnbinding, error) {
	f.calls = append(f.calls, "unbind "+name+" "+app)
	return api.RedisCacheUnbinding{Cache: name, App: app, EnvUnset: "REDIS_URL"}, nil
}

func writeManifest(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func manifestBinding(app, key, source string) api.RedisCacheBindingInfo {
	return api.RedisCacheBindingInfo{App: app, EnvKey: key, Source: source}
}

// TestDeployManifestRedisCaches pins how a production deploy applies
// gregale.yaml caches: (ADR-20261116192126 amendment 3).
func TestDeployManifestRedisCaches(t *testing.T) {
	tests := []struct {
		name        string
		manifest    string
		environment string
		caches      []api.RedisCache
		wantCalls   []string
		wantErr     string
	}{
		{
			name:      "missing cache with create is created then bound",
			manifest:  "caches:\n  - cache: sessions\n    create:\n      memory: 64\n",
			wantCalls: []string{"list", "create sessions", "bind sessions web REDIS_URL manifest"},
		},
		{
			name:      "missing cache without create fails",
			manifest:  "caches:\n  - cache: sessions\n",
			wantCalls: []string{"list"},
			wantErr:   "add `create: true` under it",
		},
		{
			name:      "already bound by the manifest is left alone",
			manifest:  "caches:\n  - cache: sessions\n",
			caches:    []api.RedisCache{{Name: "sessions", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "manifest")}}},
			wantCalls: []string{"list"},
		},
		{
			name:      "a hand binding is left alone, never taken over",
			manifest:  "caches:\n  - cache: sessions\n",
			caches:    []api.RedisCache{{Name: "sessions", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "cli")}}},
			wantCalls: []string{"list"},
		},
		{
			name:      "a Compose binding under another variable is left alone",
			manifest:  "caches:\n  - cache: sessions\n",
			caches:    []api.RedisCache{{Name: "sessions", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "CACHE_URL", "compose")}}},
			wantCalls: []string{"list"},
		},
		{
			name:     "a dropped manifest binding is removed, hand and other-app ones kept",
			manifest: "labels:\n  team: web\n",
			caches: []api.RedisCache{
				{Name: "old", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "manifest"), manifestBinding("worker", "REDIS_URL", "manifest")}},
				{Name: "manual", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "CACHE_URL", "cli")}},
				{Name: "composed", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "QUEUE_URL", "compose")}},
			},
			wantCalls: []string{"list", "unbind old web"},
		},
		{
			name:      "a variable moved to another cache is unbound before the new bind",
			manifest:  "caches:\n  - cache: fresh\n",
			caches:    []api.RedisCache{{Name: "old", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "manifest")}}, {Name: "fresh"}},
			wantCalls: []string{"list", "unbind old web", "bind fresh web REDIS_URL manifest"},
		},
		{
			name:      "a changed variable rebinds",
			manifest:  "caches:\n  - cache: sessions\n    env: CACHE_URL\n",
			caches:    []api.RedisCache{{Name: "sessions", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "manifest")}}},
			wantCalls: []string{"list", "unbind sessions web", "bind sessions web CACHE_URL manifest"},
		},
		{
			name:      "entries for another app are skipped",
			manifest:  "caches:\n  - cache: sessions\n    app: worker\n",
			wantCalls: []string{"list"},
		},
		{
			name:        "environment deploys do nothing",
			manifest:    "caches:\n  - cache: sessions\n",
			environment: "staging",
		},
		{
			name: "no gregale.yaml does nothing",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeManifest(t, tt.manifest)
			client := &fakeRedisManifestClient{caches: tt.caches}
			var out bytes.Buffer
			previous := *main.OsStdout
			*main.OsStdout = &out
			t.Cleanup(func() { *main.OsStdout = previous })
			err := main.DeployManifestRedisCaches(context.Background(), client, "web", dir, tt.environment)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("err = %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
			if !slices.Equal(client.calls, tt.wantCalls) {
				t.Fatalf("calls = %q, want %q", client.calls, tt.wantCalls)
			}
		})
	}
}

// A refused create fails the deploy before any binding is removed, so the
// running app keeps its variables.
func TestDeployManifestRedisCachesCreatesBeforePrune(t *testing.T) {
	client := &fakeRedisManifestClient{
		caches:    []api.RedisCache{{Name: "old", Bindings: []api.RedisCacheBindingInfo{manifestBinding("web", "REDIS_URL", "manifest")}}},
		createErr: &main.APIError{Problem: api.Problem{Status: 409, Code: "managed_redis_limit", Title: "Cache limit"}},
	}
	err := main.DeployManifestRedisCaches(context.Background(), client, "web", writeManifest(t, "caches:\n  - cache: fresh\n    create: true\n"), "")
	if err == nil || !slices.Equal(client.calls, []string{"list", "create fresh"}) {
		t.Fatalf("err = %v calls = %q, want the create refused before any unbind", err, client.calls)
	}
}

// Against an apid from before binding sources the bind is sent again
// without `source`; it then counts as a hand binding.
func TestDeployManifestRedisCachesOldAPID(t *testing.T) {
	client := &fakeRedisManifestClient{oldAPID: true, caches: []api.RedisCache{{Name: "sessions"}}}
	if err := main.DeployManifestRedisCaches(context.Background(), client, "web", writeManifest(t, "caches:\n  - cache: sessions\n"), ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"list", "bind sessions web REDIS_URL manifest", "bind sessions web REDIS_URL "}
	if !slices.Equal(client.calls, want) {
		t.Fatalf("calls = %q, want %q", client.calls, want)
	}
}

// A deploy with nothing declared ignores a cache listing it may not read
// (no managed Redis, or a deploy-only key); one that declares caches fails.
func TestDeployManifestRedisCachesListRefused(t *testing.T) {
	refused := &main.APIError{Problem: api.Problem{Status: 403, Code: "forbidden", Title: "Forbidden"}}
	client := &fakeRedisManifestClient{listed: refused}
	if err := main.DeployManifestRedisCaches(context.Background(), client, "web", writeManifest(t, "labels:\n  team: web\n"), ""); err != nil {
		t.Fatalf("nothing declared: err = %v", err)
	}
	err := main.DeployManifestRedisCaches(context.Background(), client, "web", writeManifest(t, "caches:\n  - cache: sessions\n"), "")
	if err == nil || !strings.Contains(err.Error(), "deploy token or a deploy:write key cannot") {
		t.Fatalf("declared: err = %v", err)
	}
}

func TestManifestRedisDrift(t *testing.T) {
	cache := api.RedisCache{Name: "sessions", MemoryMB: 256, EvictionPolicy: "allkeys-lru", IdleTimeoutS: 900}
	if note := main.ManifestRedisDrift(cache, gregalemanifest.CacheCreate{}); note != "" {
		t.Fatalf("defaults drift = %q", note)
	}
	if note := main.ManifestRedisDrift(cache, gregalemanifest.CacheCreate{MemoryMB: 256, EvictionPolicy: "allkeys-lru"}); note != "" {
		t.Fatalf("same settings drift = %q", note)
	}
	note := main.ManifestRedisDrift(cache, gregalemanifest.CacheCreate{MemoryMB: 128, IdleTimeoutS: 3600})
	for _, want := range []string{"memory 256 MB (gregale.yaml: 128)", "idle timeout 900 s (gregale.yaml: 3600)", "gregale redis resize sessions --memory 128 --idle-timeout 3600"} {
		if !strings.Contains(note, want) {
			t.Fatalf("drift = %q, want %q", note, want)
		}
	}
}

func TestManifestRedisPlanLines(t *testing.T) {
	dir := writeManifest(t, "caches:\n  - cache: sessions\n    create: true\n  - cache: jobs\n    env: JOBS_URL\n  - cache: other\n    app: worker\n")
	got := main.ManifestRedisPlanLines(dir, "web", "")
	want := []string{"sessions as REDIS_URL (created at 128 MB if missing)", "jobs as JOBS_URL"}
	if !slices.Equal(got, want) {
		t.Fatalf("plan = %q, want %q", got, want)
	}
	if lines := main.ManifestRedisPlanLines(dir, "web", "staging"); lines != nil {
		t.Fatalf("environment plan = %q", lines)
	}
}

// gregale add redis appends to caches:, keeps the rest of the file and its
// indentation, and changes nothing when the entry is already there.
func TestMergeManifestRedisEntry(t *testing.T) {
	entry := gregalemanifest.CacheDependency{Cache: "sessions", Create: &gregalemanifest.CacheCreate{}}
	before := []byte("# my app\nprotection: on\nlabels:\n    team: web\ncaches:\n    - cache: jobs\n      env: JOBS_URL\n")
	after, changed, err := main.MergeManifestRedisEntry(before, entry)
	if err != nil || !changed {
		t.Fatalf("merge = %v, %v", changed, err)
	}
	text := string(after)
	for _, want := range []string{"# my app", "protection: on", "    team: web", "    - cache: jobs\n      env: JOBS_URL", "    - cache: sessions\n      create: true"} {
		if !strings.Contains(text, want) {
			t.Fatalf("merged gregale.yaml lacks %q:\n%s", want, text)
		}
	}
	again, changed, err := main.MergeManifestRedisEntry(after, entry)
	if err != nil || changed || !bytes.Equal(again, after) {
		t.Fatalf("second merge changed = %v err = %v", changed, err)
	}
	fresh, changed, err := main.MergeManifestRedisEntry(nil, gregalemanifest.CacheDependency{Cache: "sessions", EnvironmentKey: "CACHE_URL", Create: &gregalemanifest.CacheCreate{MemoryMB: 64}})
	if err != nil || !changed || string(fresh) != "caches:\n  - cache: sessions\n    env: CACHE_URL\n    create:\n      memory: 64\n" {
		t.Fatalf("new gregale.yaml = %q, %v, %v", fresh, changed, err)
	}
	// An entry without app: already covers every app deployed from here.
	if _, changed, err := main.MergeManifestRedisEntry([]byte("caches:\n  - cache: sessions\n"), gregalemanifest.CacheDependency{Cache: "sessions", App: "worker", Create: &gregalemanifest.CacheCreate{}}); err != nil || changed {
		t.Fatalf("unscoped duplicate: changed = %v, %v", changed, err)
	}
	// Another app's entry creates the cache, so this one does not.
	shared, changed, err := main.MergeManifestRedisEntry([]byte("caches:\n  - cache: shared\n    app: api\n    create: true\n"),
		gregalemanifest.CacheDependency{Cache: "shared", App: "worker", Create: &gregalemanifest.CacheCreate{}})
	if err != nil || !changed || !strings.Contains(string(shared), "app: worker") || strings.Count(string(shared), "create") != 1 {
		t.Fatalf("shared cache: %q, %v, %v", shared, changed, err)
	}
	if _, _, err := main.MergeManifestRedisEntry([]byte("caches: sessions\n"), entry); err == nil {
		t.Fatal("caches that is not a list was rewritten")
	}
	clash := []byte("caches:\n  - cache: jobs\n")
	if _, _, err := main.MergeManifestRedisEntry(clash, entry); err == nil || !strings.Contains(err.Error(), "--environment-key") {
		t.Fatalf("second cache on REDIS_URL: err = %v, want a hint naming --environment-key", err)
	}
}
