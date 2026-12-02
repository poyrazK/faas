// adr: 20261130214124
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type secretGroupCall struct{ method, path, body string }

func secretGroupServer(t *testing.T) *[]secretGroupCall {
	t.Helper()
	var mu sync.Mutex
	calls := []secretGroupCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		mu.Lock()
		calls = append(calls, secretGroupCall{r.Method, r.URL.RequestURI(), body.String()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(path, "/reach"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupReachResponse{Group: "stripe-live", Apps: []api.SecretGroupReachApp{
				{App: "api", Scope: "default", Instances: 2, StaleInstances: 1},
				{App: "worker", Scope: "default"},
			}})
		case strings.HasSuffix(path, "/links") && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(api.SecretGroupLinksResponse{Group: "stripe-live", Limit: 100, Links: []api.SecretGroupLink{
				{ID: "l-env", Target: api.SecretGroupTargetEnvironment, Project: "shop", Environment: "production"},
				{ID: "l-app", Target: api.SecretGroupTargetApp, App: "api", Scope: "default"},
			}})
		case strings.HasSuffix(path, "/links"):
			var req api.CreateSecretGroupLinkRequest
			_ = json.Unmarshal(body.Bytes(), &req)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SecretGroupLink{ID: "l-new", Target: api.SecretGroupTargetEnvironment, Project: req.Project, Environment: req.Environment})
		case strings.HasSuffix(path, "/restart"):
			_ = json.NewEncoder(w).Encode(api.AppRestartResponse{})
		case strings.HasSuffix(path, "/versions"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupValueVersionsResponse{Group: "stripe-live", Key: "STRIPE_KEY",
				Current:  &api.SecretGroupValue{Key: "STRIPE_KEY", Version: 3, ValueHash: "hcur"},
				Versions: []api.SecretGroupValueVersion{{Version: 2, ValueHash: "hprev", ReplacedBy: "set"}, {Version: 1, ValueHash: "hold", ReplacedBy: "delete"}}})
		case strings.HasSuffix(path, "/undo"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupValueUndoResponse{Group: "stripe-live",
				Value: api.SecretGroupValue{Key: "STRIPE_KEY", Version: 4}, Restored: api.SecretGroupValueVersion{Version: 2}})
		case strings.Contains(path, "/values/"):
			key := strings.TrimSuffix(path[strings.LastIndex(path, "/values/")+len("/values/"):], "/rotate")
			_ = json.NewEncoder(w).Encode(api.SecretGroupValueResponse{Group: "stripe-live", Value: api.SecretGroupValue{Key: key, Version: 2}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &calls
}

func runSecretGroup(t *testing.T, args ...string) (int, string) {
	t.Helper()
	out := &bytes.Buffer{}
	old := *main.OsStdout
	*main.OsStdout = out
	defer func() { *main.OsStdout = old }()
	code := main.Run(append([]string{"secret-group"}, args...))
	return code, out.String()
}

// Under --json, link prints the created link as JSON and no prose.
func TestSecretGroupCLIJSON(t *testing.T) {
	secretGroupServer(t)
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	var out bytes.Buffer
	code := main.CaptureStdoutSwap(t, &out, func() int {
		return main.CmdSecretGroup([]string{"link", "stripe-live", "--project", "shop", "--env", "production", "--org", "acme"})
	})
	var link api.SecretGroupLink
	if code != 0 || json.Unmarshal(out.Bytes(), &link) != nil || link.ID != "l-new" || link.Environment != "production" {
		t.Fatalf("link --json = %d %q", code, out.String())
	}
}

func TestSecretGroupCLI(t *testing.T) {
	calls := secretGroupServer(t)
	base := "/v1/orgs/acme/secret-groups/stripe-live"

	code, out := runSecretGroup(t, "link", "stripe-live", "--project", "shop", "--env", "production", "--org", "acme")
	if code != 0 || !strings.Contains(out, "Linked stripe-live to environment shop/production") {
		t.Fatalf("link = %d %q", code, out)
	}
	code, out = runSecretGroup(t, "rotate", "stripe-live", "STRIPE_KEY=sk_live_secret", "--restart", "--org", "acme")
	if code != 0 || strings.Contains(out, "sk_live_secret") || !strings.Contains(out, "api (scope default): restarting") ||
		!strings.Contains(out, "worker (scope default): no running instances") {
		t.Fatalf("rotate --restart = %d %q", code, out)
	}
	if code, out = runSecretGroup(t, "unlink", "stripe-live", "--app", "api", "--env", "production", "--org", "acme"); code != 0 || !strings.Contains(out, "Unlinked stripe-live from app api") {
		t.Fatalf("unlink = %d %q", code, out)
	}
	if code, _ = runSecretGroup(t, "link", "stripe-live", "--project", "shop"); code == 0 {
		t.Fatal("link without --env succeeded")
	}

	want := []string{
		"POST " + base + "/links",
		"POST " + base + "/values/STRIPE_KEY/rotate",
		"GET " + base + "/reach",
		"POST /v1/apps/api/restart?fresh=true",
		"GET " + base + "/links",
		"DELETE " + base + "/links/l-app",
	}
	var got []string
	for _, call := range *calls {
		got = append(got, call.method+" "+call.path)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains((*calls)[0].body, `"environment":"production"`) {
		t.Fatalf("link body = %s", (*calls)[0].body)
	}
}

func TestSecretGroupCLIHistoryUndo(t *testing.T) {
	calls := secretGroupServer(t)
	base := "/v1/secret-groups/stripe-live"

	code, out := runSecretGroup(t, "history", "stripe-live", "STRIPE_KEY")
	if code != 0 || !strings.Contains(out, "v3 (hash hcur)") || !strings.Contains(out, "v2 (hash hprev) replaced") ||
		!strings.Contains(out, "v1 (hash hold) unset") || !strings.Contains(out, "rotate stripe-live --undo STRIPE_KEY") {
		t.Fatalf("history = %d %q", code, out)
	}
	code, out = runSecretGroup(t, "rotate", "stripe-live", "--undo", "STRIPE_KEY", "--restart")
	if code != 0 || !strings.Contains(out, "Restored STRIPE_KEY in stripe-live to the value from v2 (now v4)") ||
		!strings.Contains(out, "api (scope default): restarting") {
		t.Fatalf("rotate --undo = %d %q", code, out)
	}
	if code, _ = runSecretGroup(t, "rotate", "stripe-live", "--undo"); code == 0 {
		t.Fatal("rotate --undo without a key succeeded")
	}
	if code, _ = runSecretGroup(t, "unset", "stripe-live", "STRIPE_KEY", "--purge-history"); code != 0 {
		t.Fatalf("unset --purge-history = %d", code)
	}

	want := []string{
		"GET " + base + "/values/STRIPE_KEY/versions",
		"POST " + base + "/values/STRIPE_KEY/undo",
		"GET " + base + "/reach",
		"POST /v1/apps/api/restart?fresh=true",
		"DELETE " + base + "/values/STRIPE_KEY?purge_history=true",
	}
	var got []string
	for _, call := range *calls {
		got = append(got, call.method+" "+call.path)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
