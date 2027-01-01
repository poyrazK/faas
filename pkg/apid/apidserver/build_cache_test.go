// adr: 20270101141700 §3 — build cache keys reach only the build cache, a read
// key cannot write it, and deploy:write cannot use it.
package apidserver_test

import (
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBuildCacheKeyScopes(t *testing.T) {
	e := entityAPISetup(t)
	keyWith := func(scope string) string {
		t.Helper()
		plaintext, hash, err := api.GenerateAPIKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.CreateAPIKey(t.Context(), e.acct.ID, hash, scope, []string{scope}); err != nil {
			t.Fatal(err)
		}
		return plaintext
	}
	admin, writer, reader, deployer := keyWith(api.ScopeAdmin), keyWith(api.ScopeBuildCacheWrite), keyWith(api.ScopeBuildCacheRead), keyWith(api.ScopeDeployWrite)
	const artifact = api.BuildCacheTurboPath + "/v8/artifacts/abc123"
	for _, tc := range []struct {
		name, key, method, path string
		allowed                 bool
	}{
		{"admin writes", admin, http.MethodPut, artifact, true},
		{"writer writes", writer, http.MethodPut, artifact, true},
		{"writer reads", writer, http.MethodGet, artifact, true},
		{"writer clears", writer, http.MethodDelete, "/v1/build-cache", true},
		{"writer deploys", writer, http.MethodPost, "/v1/apps", false},
		{"reader reads", reader, http.MethodGet, artifact, true},
		{"reader status", reader, http.MethodGet, api.BuildCacheTurboPath + "/v8/artifacts/status", true},
		{"reader events", reader, http.MethodPost, api.BuildCacheTurboPath + "/v8/artifacts/events", true},
		{"reader usage", reader, http.MethodGet, "/v1/build-cache", true},
		{"reader writes", reader, http.MethodPut, artifact, false},
		{"reader clears", reader, http.MethodDelete, "/v1/build-cache", false},
		{"reader lists apps", reader, http.MethodGet, "/v1/apps", false},
		{"writer writes a file", writer, http.MethodPut, "/v1/build-cache/gradle/abc", true},
		{"writer makes a folder", writer, "MKCOL", "/v1/build-cache/sccache/a/", true},
		{"reader reads a file", reader, http.MethodGet, "/v1/build-cache/bazel/cas/abc", true},
		{"reader looks up a file", reader, "PROPFIND", "/v1/build-cache/sccache/a/abc", true},
		{"reader writes a file", reader, http.MethodPut, "/v1/build-cache/gradle/abc", false},
		{"reader makes a folder", reader, "MKCOL", "/v1/build-cache/sccache/a/", false},
		{"deployer reads a file", deployer, http.MethodGet, "/v1/build-cache/gradle/abc", false},
		{"deployer writes", deployer, http.MethodPut, artifact, false},
		{"deployer reads", deployer, http.MethodGet, artifact, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := http.StatusForbidden
			if tc.allowed {
				want = http.StatusNotFound // past the scope check; this server has no cache
			}
			r := e.do(t, tc.method, tc.path, nil, map[string]string{"Authorization": "Bearer " + tc.key})
			if r.Code != want {
				t.Errorf("got %d %s, want %d", r.Code, r.Body.String(), want)
			}
			// Gradle can only send the key as a Basic password.
			basic := "Basic " + base64.StdEncoding.EncodeToString([]byte("gregale:"+tc.key))
			if r := e.do(t, tc.method, tc.path, nil, map[string]string{"Authorization": basic}); tc.path != "/v1/apps" && r.Code != want {
				t.Errorf("with Basic got %d %s, want %d", r.Code, r.Body.String(), want)
			}
		})
	}
}
