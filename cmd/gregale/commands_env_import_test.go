package main_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
)

type fakeImportRunner struct {
	out  string
	name string
}

func (f *fakeImportRunner) Run(_ context.Context, name string, _ []string) ([]byte, error) {
	f.name = name
	return []byte(f.out), nil
}

func useImportRunner(t *testing.T, out string) *fakeImportRunner {
	t.Helper()
	r := &fakeImportRunner{out: out}
	prev := *main.SecretImportRunner
	*main.SecretImportRunner = r
	t.Cleanup(func() { *main.SecretImportRunner = prev })
	return r
}

// importServer serves an app with sealed key B and plain key P, and records
// the keys written by PUT, across app secrets and group values.
func importServer(t *testing.T, quota, count int) func() []string {
	t.Helper()
	return importServerWithApp(t, quota, count, "running", "")
}

// importServerWithApp also serves GET /v1/apps/hello with the app's status
// and resource plan; the fresh restart endpoint refuses a parked app.
func importServerWithApp(t *testing.T, quota, count int, status, plan string) func() []string {
	t.Helper()
	var mu sync.Mutex
	var puts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case r.Method == http.MethodPut:
			parts := strings.Split(path, "/")
			mu.Lock()
			puts = append(puts, parts[len(parts)-1])
			mu.Unlock()
			if strings.Contains(path, "/secret-groups/") {
				_ = json.NewEncoder(w).Encode(api.SecretGroupValueResponse{Group: "stripe", Value: api.SecretGroupValue{Key: parts[len(parts)-1], Version: 1}})
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case strings.HasSuffix(path, "/secrets"):
			_ = json.NewEncoder(w).Encode(api.AppSecretListResponse{Quota: quota, Count: count,
				Secrets: []api.AppSecretResponse{{Key: "B", Scope: "default"}}})
		case strings.HasSuffix(path, "/env"):
			_ = json.NewEncoder(w).Encode(api.AppEnvListResponse{Env: []api.AppEnvResponse{{Key: "P"}}})
		case strings.HasSuffix(path, "/reach"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupReachResponse{})
		case r.Method == http.MethodGet && path == "/v1/apps/hello":
			if plan != "" {
				w.Header().Set(api.AppResourcePlanHeader, plan)
			}
			_, _ = w.Write([]byte(`{"slug":"hello","status":"` + status + `"}`))
		case r.Method == http.MethodPost && path == "/v1/apps/hello/restart":
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"title":"App not active","status":409,"code":"app_not_active","detail":"parked"}`))
		case strings.HasSuffix(path, "/secret-groups/stripe"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupResponse{Group: api.SecretGroup{Name: "stripe"},
				Values: []api.SecretGroupValue{{Key: "B"}}, KeyLimit: quota})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := append([]string(nil), puts...)
		puts = nil
		return out
	}
}

const dopplerOut = `{"DOPPLER_PROJECT":"shop","DOPPLER_CONFIG":"prd","DOPPLER_ENVIRONMENT":"prd","A":"1","B":"2","P":"3","E":""}`

func TestEnvImportApp(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		quota    int
		out      string
		wantCode int
		wantPuts string
	}{
		{name: "skips existing sealed and plain keys", args: nil, quota: 25, out: dopplerOut, wantPuts: "A"},
		{name: "overwrite replaces them", args: []string{"--overwrite"}, quota: 25, out: dopplerOut, wantPuts: "A,B,P"},
		{name: "only", args: []string{"--only", "B", "--overwrite"}, quota: 25, out: dopplerOut, wantPuts: "B"},
		{name: "prefix", args: []string{"--prefix", "SHOP_"}, quota: 25, out: dopplerOut, wantPuts: "SHOP_A,SHOP_B,SHOP_P"},
		{name: "dry run writes nothing", args: []string{"--dry-run"}, quota: 25, out: dopplerOut, wantPuts: ""},
		{name: "plan limit checked first", args: nil, quota: 1, out: dopplerOut, wantCode: 1, wantPuts: ""},
		{name: "overwritten plain key counts as a new sealed key", args: []string{"--only", "P", "--overwrite"}, quota: 1, out: dopplerOut, wantCode: 1, wantPuts: ""},
		{name: "overwritten sealed key does not count", args: []string{"--only", "B", "--overwrite"}, quota: 1, out: dopplerOut, wantPuts: "B"},
		{name: "dry run over the limit still shows the plan", args: []string{"--dry-run"}, quota: 1, out: dopplerOut, wantPuts: ""},
		{name: "invalid key stops", args: nil, quota: 25, out: `{"A":"1","bad-key":"2"}`, wantCode: 1, wantPuts: ""},
		{name: "skip invalid", args: []string{"--skip-invalid"}, quota: 25, out: `{"A":"1","bad-key":"2"}`, wantPuts: "A"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			puts := importServer(t, tt.quota, 1)
			runner := useImportRunner(t, tt.out)
			_, _, restore := main.SwapIO(t)
			defer restore()
			args := append([]string{"env", "import", "doppler:shop/prd", "--app", "hello"}, tt.args...)
			if code := main.Run(args); code != tt.wantCode {
				t.Fatalf("exit = %d, want %d", code, tt.wantCode)
			}
			if got := strings.Join(puts(), ","); got != tt.wantPuts {
				t.Fatalf("PUT keys = %q, want %q", got, tt.wantPuts)
			}
			if runner.name != "doppler" {
				t.Fatalf("ran %q, want doppler", runner.name)
			}
		})
	}
}

func TestEnvImportDryRunJSONNamesNoValues(t *testing.T) {
	importServer(t, 25, 1)
	useImportRunner(t, dopplerOut)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "import", "doppler:shop/prd", "--app", "hello", "--dry-run"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	out := stdout.String()
	var receipt struct {
		Result          string   `json:"result"`
		Created         []string `json:"created"`
		SkippedExisting []string `json:"skipped_existing"`
		SkippedEmpty    []string `json:"skipped_empty"`
	}
	if err := json.Unmarshal([]byte(out), &receipt); err != nil {
		t.Fatalf("receipt %q: %v", out, err)
	}
	if receipt.Result != "dry_run" || strings.Join(receipt.Created, ",") != "A" ||
		strings.Join(receipt.SkippedExisting, ",") != "B,P" || strings.Join(receipt.SkippedEmpty, ",") != "E" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if strings.Contains(out, `"1"`) || strings.Contains(out, `"2"`) {
		t.Fatalf("receipt carries a value: %s", out)
	}
}

func TestEnvImportSecretGroup(t *testing.T) {
	puts := importServer(t, 25, 1)
	useImportRunner(t, `{"SecretString":"{\"A\":\"1\",\"B\":\"2\"}"}`)
	_, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"env", "import", "aws-sm:prod/stripe", "--secret-group", "stripe"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if got := strings.Join(puts(), ","); got != "A" {
		t.Fatalf("PUT keys = %q, want A", got)
	}
}

func TestEnvImportRefusesBadInput(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "two targets", args: []string{"env", "import", "doppler:shop/prd", "--app", "hello", "--secret-group", "stripe"}},
		{name: "flag-like source", args: []string{"env", "import", "vault:-address=x"}},
		{name: "key off aws", args: []string{"env", "import", "doppler:shop/prd", "--app", "hello", "--key", "X"}},
		{name: "restart project env", args: []string{"env", "import", "doppler:shop/prd", "--project-env", "shop/prod", "--restart"}},
		{name: "no source", args: []string{"env", "import", "--app", "hello"}},
		{name: "invalid --key even with --skip-invalid", args: []string{"env", "import", "aws-sm:prod/token", "--key", "my-token", "--skip-invalid", "--app", "hello"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			puts := importServer(t, 25, 1)
			runner := useImportRunner(t, dopplerOut)
			_, _, restore := main.SwapIO(t)
			defer restore()
			if code := main.Run(tt.args); code == 0 {
				t.Fatal("accepted")
			}
			if runner.name != "" || len(puts()) != 0 {
				t.Fatalf("ran %q or wrote before refusing", runner.name)
			}
		})
	}
}

var _ secretimport.Runner = (*fakeImportRunner)(nil)

func TestEnvImportDryRunOverLimitWarns(t *testing.T) {
	importServer(t, 1, 1)
	useImportRunner(t, dopplerOut)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "import", "doppler:shop/prd", "--app", "hello", "--dry-run"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var receipt struct {
		Created      []string `json:"created"`
		LimitWarning string   `json:"limit_warning"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if strings.Join(receipt.Created, ",") != "A" || !strings.Contains(receipt.LimitWarning, "allows 1 sealed key") {
		t.Fatalf("receipt = %+v", receipt)
	}
}

func TestEnvImportDryRunShowsPlanDespiteInvalidKey(t *testing.T) {
	puts := importServer(t, 25, 1)
	useImportRunner(t, `{"A":"1","my-key":"2"}`)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "import", "doppler:shop/prd", "--app", "hello", "--dry-run"}); code != 0 {
		t.Fatalf("exit = %d, out = %s", code, stdout.String())
	}
	var receipt struct {
		Created        []string `json:"created"`
		SkippedInvalid []string `json:"skipped_invalid"`
		LimitWarning   string   `json:"limit_warning"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if strings.Join(receipt.Created, ",") != "A" || strings.Join(receipt.SkippedInvalid, ",") != "my-key" ||
		!strings.Contains(receipt.LimitWarning, "not valid Gregale keys") || len(puts()) != 0 {
		t.Fatalf("receipt = %+v", receipt)
	}
}

// PORT is saved but never reaches the app; the plan says so before the write
// (a dry run too) and the JSON receipt names it, instead of a warning printed
// only after the key was stored.
func TestEnvImportWarnsAboutPlatformOwnedKeys(t *testing.T) {
	for _, dryRun := range []bool{true, false} {
		t.Run(fmt.Sprintf("dry_run=%v", dryRun), func(t *testing.T) {
			importServer(t, 25, 1)
			useImportRunner(t, `{"PORT":"8080","A":"1"}`)
			args := []string{"env", "import", "doppler:shop/prd", "--app", "hello"}
			if dryRun {
				args = append(args, "--dry-run")
			}
			stdout, _, restore := main.SwapIO(t)
			defer restore()
			if code := main.Run(args); code != 0 {
				t.Fatalf("exit = %d", code)
			}
			out := stdout.String()
			if !strings.Contains(out, "PORT (saved, but Gregale sets it at runtime)") || strings.Contains(out, "A (saved") {
				t.Fatalf("stdout = %q", out)
			}
		})
	}
	importServer(t, 25, 1)
	useImportRunner(t, `{"PORT":"8080"}`)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "import", "doppler:shop/prd", "--app", "hello", "--dry-run"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	var receipt struct {
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if len(receipt.Warnings) != 1 || !strings.HasPrefix(receipt.Warnings[0], "PORT is saved but ignored") {
		t.Fatalf("warnings = %q", receipt.Warnings)
	}
}

func TestEnvImportUsageGoesToCapturedStderr(t *testing.T) {
	importServer(t, 25, 1)
	_, stderr, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"env", "import", "--app", "hello"}); code == 0 {
		t.Fatal("accepted a missing source")
	}
	if !strings.Contains(stderr(), "gregale env import") {
		t.Fatalf("stderr = %q", stderr())
	}
}

func TestEnvImportRestartWithNothingWrittenSaysSo(t *testing.T) {
	puts := importServer(t, 25, 1)
	useImportRunner(t, `{"B":"2"}`)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"env", "import", "doppler:shop/prd", "--app", "hello", "--restart"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if len(puts()) != 0 || !strings.Contains(stdout.String(), "nothing was restarted") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

// TestEnvImportPartialFailureRemovesPlainCopies pins the cleanup after a
// failed write: a key already sealed must not keep its plain copy.
func TestEnvImportPartialFailureRemovesPlainCopies(t *testing.T) {
	var mu sync.Mutex
	var configPut map[string]json.RawMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		path := r.URL.Path
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/secrets"):
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentSharedSecretsResponse{Limit: 25})
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/config"):
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentConfigResponse{Version: 3,
				Values: json.RawMessage(`{"API_KEY":"old","DATABASE_URL":"old","region":"us"}`)})
		case r.Method == http.MethodPut && strings.HasSuffix(path, "/secrets/API_KEY"):
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentSharedSecretResponse{})
		case r.Method == http.MethodPut && strings.HasSuffix(path, "/secrets/DATABASE_URL"):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"title":"Bad value","status":400,"code":"invalid_value","detail":"bad"}`))
		case r.Method == http.MethodPut && strings.HasSuffix(path, "/config"):
			var req api.UpdateProjectEnvironmentConfigRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			_ = json.Unmarshal(req.Values, &configPut)
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.ProjectEnvironmentConfigResponse{Version: 4, Values: req.Values})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	useImportRunner(t, `{"data":{"API_KEY":"new","DATABASE_URL":"new"}}`)
	_, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"env", "import", "vault:secret/shop", "--project-env", "shop/prod", "--overwrite"}); code == 0 {
		t.Fatal("a failed write exited 0")
	}
	mu.Lock()
	defer mu.Unlock()
	if configPut == nil {
		t.Fatal("plain copies were not cleaned up after the failed write")
	}
	if _, ok := configPut["API_KEY"]; ok {
		t.Fatalf("sealed API_KEY kept its plain copy: %v", configPut)
	}
	if _, ok := configPut["DATABASE_URL"]; !ok {
		t.Fatalf("DATABASE_URL was not sealed, yet its plain value was removed: %v", configPut)
	}
}

func TestEnvImportRefusesOversizedValuesBeforeWriting(t *testing.T) {
	big := strings.Repeat("x", 5000) // over Free's 4K per-secret value limit
	for _, dryRun := range []bool{false, true} {
		puts := importServerWithApp(t, 25, 1, "running", "free")
		useImportRunner(t, `{"A":"1","C":"`+big+`"}`)
		stdout, _, restore := main.SwapIO(t)
		args := []string{"env", "import", "doppler:shop/prd", "--app", "hello"}
		if dryRun {
			args = append([]string{"--json"}, append(args, "--dry-run")...)
		}
		code := main.Run(args)
		out := stdout.String()
		restore()
		if got := puts(); len(got) != 0 {
			t.Fatalf("dryRun=%v wrote %v", dryRun, got)
		}
		if !dryRun && code == 0 {
			t.Fatal("an import with an oversized value exited 0")
		}
		if dryRun && (code != 0 || !strings.Contains(out, "byte limit per secret: C")) {
			t.Fatalf("dry run exit=%d out=%s", code, out)
		}
	}
}

func TestEnvImportRestartOfParkedAppSucceeds(t *testing.T) {
	puts := importServerWithApp(t, 25, 1, "evicted_cold", "")
	useImportRunner(t, `{"A":"1"}`)
	stdout, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "import", "doppler:shop/prd", "--app", "hello", "--restart"}); code != 0 {
		t.Fatalf("exit = %d, out = %s", code, stdout.String())
	}
	if got := strings.Join(puts(), ","); got != "A" {
		t.Fatalf("PUT keys = %q", got)
	}
	var receipt struct {
		Result   string   `json:"result"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Result != "applied" || len(receipt.Warnings) != 1 || !strings.Contains(receipt.Warnings[0], "parked") {
		t.Fatalf("receipt = %+v", receipt)
	}
}

// TestEnvImportTakesEnvForScope pins the tree spelling the docs and help use:
// `--env production` names the scope.
func TestEnvImportTakesEnvForScope(t *testing.T) {
	puts := importServer(t, 25, 1)
	useImportRunner(t, `{"A":"1"}`)
	_, _, restore := main.SwapIO(t)
	defer restore()
	if code := main.Run([]string{"env", "import", "doppler:shop/prd", "--app", "hello", "--env", "production"}); code != 0 {
		t.Fatalf("exit = %d", code)
	}
	if got := strings.Join(puts(), ","); got != "A" {
		t.Fatalf("PUT keys = %q", got)
	}
}
