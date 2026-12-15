package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// `project export` writes a cache bound to a project app as a valkey service
// with its size and policy, and points the app's variable at it (prod hunt
// 2026-12-05: the export dropped the cache and left REDIS_URL unset).
func TestProjectExportRedisCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects/shop":
			_, _ = w.Write([]byte(`{"slug":"shop","exclusions":[],"workloads":[{"slug":"shop-web","workload_name":"web","status":"active"}]}`))
		case "/v1/apps/shop-web":
			_, _ = w.Write([]byte(`{"slug":"shop-web","visibility":"public","ram_mb":256,"manifest":{"port":8080}}`))
		case "/v1/apps/shop-web/env":
			_, _ = w.Write([]byte(`{"env":[{"key":"REDIS_URL"}],"quota_max":100,"count":1}`))
		case "/v1/apps/shop-web/deployments":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/v1/redis":
			_, _ = w.Write([]byte(`{"caches":[
				{"name":"shop-redis","memory_mb":256,"eviction_policy":"allkeys-lfu","bindings":[{"app":"shop-web","env_key":"REDIS_URL","source":"compose"},{"app":"shop-web","env_key":"STAGING_URL","source":"cli","environment":"staging"}]},
				{"name":"other","memory_mb":128,"bindings":[{"app":"elsewhere","env_key":"REDIS_URL","source":"cli"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")

	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"projects", "export", "shop"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	var doc struct {
		Services map[string]struct {
			Image       string            `yaml:"image"`
			Command     []string          `yaml:"command"`
			Expose      []string          `yaml:"expose"`
			Environment map[string]string `yaml:"environment"`
			DependsOn   []string          `yaml:"depends_on"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("not YAML: %v\n%s", err, out)
	}
	cache, ok := doc.Services["redis"]
	if !ok || !strings.HasPrefix(cache.Image, "valkey/valkey") ||
		strings.Join(cache.Command, " ") != "valkey-server --maxmemory 256mb --maxmemory-policy allkeys-lfu" ||
		len(cache.Expose) != 1 || cache.Expose[0] != "6379" {
		t.Fatalf("cache service = %+v (present %v)\n%s", cache, ok, out)
	}
	if _, leaked := doc.Services["other"]; leaked {
		t.Fatalf("exported a cache no project app is bound to:\n%s", out)
	}
	web := doc.Services["web"]
	if web.Environment["REDIS_URL"] != "redis://redis:6379" || len(web.DependsOn) != 1 || web.DependsOn[0] != "redis" {
		t.Fatalf("web = %+v\n%s", web, out)
	}
	if _, staged := web.Environment["STAGING_URL"]; staged {
		t.Fatalf("exported a staging binding:\n%s", out)
	}
}
