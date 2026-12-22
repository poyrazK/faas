// adr: 20261218082208
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type envSyncCall struct{ method, path, body string }

func envSyncServer(t *testing.T) *[]envSyncCall {
	t.Helper()
	var mu sync.Mutex
	calls := []envSyncCall{}
	item := api.SecretSync{ID: "s-1", Provider: "doppler", Source: "doppler:shop/prd",
		Target: api.SecretSyncTarget{Kind: "app", App: "api", Scope: "production"}, Status: "active",
		IntervalSeconds: 300, NextRunAt: time.Unix(0, 0), Keys: []string{"A", "B"}, Only: []string{}, LastChangedKeys: []string{"A"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		mu.Lock()
		calls = append(calls, envSyncCall{r.Method, r.URL.Path, body.String()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case (r.URL.Path == "/v1/secret-syncs" || r.URL.Path == "/v1/orgs/acme/secret-syncs") && r.Method == http.MethodGet:
			paused := item
			paused.ID, paused.Status = "s-2", "paused_large_removal"
			_ = json.NewEncoder(w).Encode(api.SecretSyncsResponse{Syncs: []api.SecretSync{item, paused}})
		case r.URL.Path == "/v1/secret-syncs/s-1/webhook-secret":
			_ = json.NewEncoder(w).Encode(api.SecretSyncResponse{Sync: &item,
				Webhook: &api.SecretSyncWebhook{URL: "https://api.example.test/v1/secret-syncs/s-1/webhook", Secret: "whsec-rotated"}})
		case r.URL.Path == "/v1/secret-syncs" || r.URL.Path == "/v1/orgs/acme/secret-syncs":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.SecretSyncResponse{Sync: &item, Plan: &api.SecretSyncPlan{Create: []string{"A", "B"}, SkippedExisting: []string{"C"}},
				Webhook: &api.SecretSyncWebhook{URL: "https://api.example.test/v1/secret-syncs/s-1/webhook", Secret: "whsec-new"}})
		default:
			_ = json.NewEncoder(w).Encode(api.SecretSyncResponse{Sync: &item})
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &calls
}

func runEnvSync(t *testing.T, stdin string, args ...string) (int, string) {
	t.Helper()
	out := &bytes.Buffer{}
	oldOut, oldIn := *main.OsStdout, *main.OsStdin
	*main.OsStdout, *main.OsStdin = out, strings.NewReader(stdin)
	defer func() { *main.OsStdout, *main.OsStdin = oldOut, oldIn }()
	code := main.Run(append([]string{"env", "sync"}, args...))
	return code, out.String()
}

// create reads the service token from stdin, never an argument, and sends
// the target, filters and options; the output names the plan.
func TestEnvSyncCreateReadsTheTokenFromStdin(t *testing.T) {
	calls := envSyncServer(t)
	code, out := runEnvSync(t, "dp.st.prd.secret\n", "create", "doppler:shop/prd", "--app", "api", "--scope", "production",
		"--only", "A, B", "--adopt", "--restart-on-change")
	if code != 0 || len(*calls) != 1 {
		t.Fatalf("code = %d, calls = %+v, out = %s", code, *calls, out)
	}
	var req api.CreateSecretSyncRequest
	if err := json.Unmarshal([]byte((*calls)[0].body), &req); err != nil {
		t.Fatal(err)
	}
	want := api.CreateSecretSyncRequest{Source: "doppler:shop/prd", Token: "dp.st.prd.secret", Only: []string{"A", "B"},
		Target: api.SecretSyncTarget{Kind: "app", App: "api", Scope: "production"}, Adopt: true, RestartOnChange: true}
	if req.Source != want.Source || req.Token != want.Token || req.Target != want.Target || !req.Adopt || !req.RestartOnChange ||
		strings.Join(req.Only, ",") != "A,B" {
		t.Fatalf("request = %+v", req)
	}
	for _, s := range []string{"Sync s-1: doppler:shop/prd → api/production", "Create: A, B", "Skipped (already set; --adopt takes them): C",
		"URL:    https://api.example.test/v1/secret-syncs/s-1/webhook", "Secret: whsec-new"} {
		if !strings.Contains(out, s) {
			t.Fatalf("output lacks %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "dp.st.") {
		t.Fatalf("output echoes the token:\n%s", out)
	}
}

func TestEnvSyncCreateRefusesAnEmptyTokenAndBadSource(t *testing.T) {
	calls := envSyncServer(t)
	if code, _ := runEnvSync(t, "", "create", "doppler:shop/prd", "--app", "api", "--scope", "production"); code == 0 {
		t.Fatal("an empty stdin created a sync")
	}
	if code, _ := runEnvSync(t, "dp.st.x", "create", "vault:secret/shop", "--app", "api", "--scope", "production"); code == 0 {
		t.Fatal("a vault source was accepted")
	}
	if len(*calls) != 0 {
		t.Fatalf("calls = %+v, want none", *calls)
	}
}

// create sends a project environment or secret group target; naming two
// targets, a malformed --project-env or --restart-on-change on a project
// environment never calls the API.
func TestEnvSyncCreateSharedTargets(t *testing.T) {
	calls := envSyncServer(t)
	for _, tc := range []struct {
		args []string
		want api.SecretSyncTarget
	}{
		{[]string{"--project-env", "shop/staging"}, api.SecretSyncTarget{Kind: api.SecretSyncTargetProjectEnvironment, Project: "shop", Environment: "staging"}},
		{[]string{"--secret-group", "payments", "--restart-on-change"}, api.SecretSyncTarget{Kind: api.SecretSyncTargetSecretGroup, Group: "payments"}},
	} {
		*calls = (*calls)[:0]
		code, out := runEnvSync(t, "dp.st.prd.secret\n", append([]string{"create", "doppler:shop/prd"}, tc.args...)...)
		if code != 0 || len(*calls) != 1 {
			t.Fatalf("%v: code = %d, calls = %+v, out = %s", tc.args, code, *calls, out)
		}
		var req api.CreateSecretSyncRequest
		if err := json.Unmarshal([]byte((*calls)[0].body), &req); err != nil {
			t.Fatal(err)
		}
		if req.Target != tc.want {
			t.Fatalf("%v: target = %+v, want %+v", tc.args, req.Target, tc.want)
		}
	}
	*calls = (*calls)[:0]
	for _, args := range [][]string{
		{"--project-env", "shop/staging", "--secret-group", "payments"},
		{"--app", "api", "--secret-group", "payments"},
		{"--project-env", "shop"},
		{"--project-env", "shop/staging", "--restart-on-change"},
	} {
		if code, _ := runEnvSync(t, "dp.st.prd.secret\n", append([]string{"create", "doppler:shop/prd"}, args...)...); code == 0 {
			t.Fatalf("%v was accepted", args)
		}
	}
	if len(*calls) != 0 {
		t.Fatalf("refused creates called the API: %+v", *calls)
	}
}

// list names each sync's status, and a held sync names the command that
// applies it.
func TestEnvSyncListAndVerbs(t *testing.T) {
	calls := envSyncServer(t)
	code, out := runEnvSync(t, "", "list")
	if code != 0 || !strings.Contains(out, "s-1  doppler:shop/prd") || !strings.Contains(out, "gregale env sync run s-2 --confirm-removals") {
		t.Fatalf("list = %d:\n%s", code, out)
	}
	for _, args := range [][]string{
		{"run", "s-1", "--confirm-removals"},
		{"detach", "s-1", "--key", "A"},
		{"delete", "s-1"},
	} {
		if code, out := runEnvSync(t, "", args...); code != 0 {
			t.Fatalf("%v = %d:\n%s", args, code, out)
		}
	}
	got := []string{}
	for _, c := range (*calls)[1:] {
		got = append(got, c.method+" "+c.path+" "+strings.TrimSpace(c.body))
	}
	want := []string{
		`POST /v1/secret-syncs/s-1/run {"confirm_removals":true}`,
		`POST /v1/secret-syncs/s-1/detach {"key":"A"}`,
		"DELETE /v1/secret-syncs/s-1 ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if code, _ := runEnvSync(t, "", "detach", "s-1"); code == 0 {
		t.Fatal("detach without --key succeeded")
	}
}

// webhook makes a new signing secret and prints it with the URL, once.
func TestEnvSyncWebhookRotatesTheSecret(t *testing.T) {
	calls := envSyncServer(t)
	code, out := runEnvSync(t, "", "webhook", "s-1")
	if code != 0 || len(*calls) != 1 || (*calls)[0].method+" "+(*calls)[0].path != "POST /v1/secret-syncs/s-1/webhook-secret" {
		t.Fatalf("code = %d, calls = %+v, out = %s", code, *calls, out)
	}
	if !strings.Contains(out, "Secret: whsec-rotated") || !strings.Contains(out, "/v1/secret-syncs/s-1/webhook") {
		t.Fatalf("output lacks the new webhook:\n%s", out)
	}
	if code, _ := runEnvSync(t, "", "webhook"); code == 0 {
		t.Fatal("webhook without an id succeeded")
	}
}

// A 1Password source is sent as written, with the token from stdin.
func TestEnvSyncCreateOnePassword(t *testing.T) {
	calls := envSyncServer(t)
	code, out := runEnvSync(t, "ops_secret\n", "create", "op://Production/stripe", "--secret-group", "stripe-live")
	if code != 0 || len(*calls) != 1 {
		t.Fatalf("code = %d, calls = %+v, out = %s", code, *calls, out)
	}
	var req api.CreateSecretSyncRequest
	if err := json.Unmarshal([]byte((*calls)[0].body), &req); err != nil {
		t.Fatal(err)
	}
	if req.Source != "op://Production/stripe" || req.Token != "ops_secret" || req.Target.Group != "stripe-live" {
		t.Fatalf("request = %+v", req)
	}
	if strings.Contains(out, "ops_secret") {
		t.Fatalf("output echoes the token:\n%s", out)
	}
}

// --org sends every verb to the organization's routes.
func TestEnvSyncOrgRoutes(t *testing.T) {
	calls := envSyncServer(t)
	for _, args := range [][]string{
		{"create", "op://Production/stripe", "--secret-group", "payments", "--org", "acme"},
		{"list", "--org", "acme"},
		{"get", "s-1", "--org", "acme"},
		{"run", "s-1", "--org", "acme"},
		{"detach", "s-1", "--key", "A", "--org", "acme"},
		{"delete", "s-1", "--org", "acme"},
	} {
		if code, out := runEnvSync(t, "ops_secret\n", args...); code != 0 {
			t.Fatalf("%v = %d:\n%s", args, code, out)
		}
	}
	got := []string{}
	for _, c := range *calls {
		got = append(got, c.method+" "+c.path)
	}
	want := []string{
		"POST /v1/orgs/acme/secret-syncs",
		"GET /v1/orgs/acme/secret-syncs",
		"GET /v1/orgs/acme/secret-syncs/s-1",
		"POST /v1/orgs/acme/secret-syncs/s-1/run",
		"POST /v1/orgs/acme/secret-syncs/s-1/detach",
		"DELETE /v1/orgs/acme/secret-syncs/s-1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
