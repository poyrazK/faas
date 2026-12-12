// adr: 20261128195037
package main_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func plainEnvServer(t *testing.T) *[]string {
	t.Helper()
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			got = append(got, r.Method+" "+r.URL.Path)
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		main.WriteJSONTest(w, api.AppEnvResponse{Key: "LOG_LEVEL"})
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return &got
}

// `env push --plain` writes readable variables through /env, and refuses the
// whole push when a value looks like a credential (ADR-20261128195037 §1.4).
func TestEnvPushPlain(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantCode int
		want     []string
	}{
		{"plain values", "LOG_LEVEL=info\nREGION=us\n", 0, []string{"PUT /v1/apps/hello/env/LOG_LEVEL", "PUT /v1/apps/hello/env/REGION"}},
		{"credential refused", "LOG_LEVEL=info\nAWS_KEY=AKIAIOSFODNN7EXAMPLE\n", 1, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			got := plainEnvServer(t)
			envFile := filepath.Join(t.TempDir(), ".env")
			if err := os.WriteFile(envFile, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if code := main.Run([]string{"env", "push", "--app", "hello", "--scope", "default", "--plain", "-f", envFile}); code != tt.wantCode {
				t.Fatalf("exit %d, want %d", code, tt.wantCode)
			}
			if strings.Join(*got, ",") != strings.Join(tt.want, ",") {
				t.Fatalf("requests %v, want %v", *got, tt.want)
			}
		})
	}
}

// `env list --json` carries plain variables beside the sealed listing.
func TestEnvListJSONIncludesPlainVariables(t *testing.T) {
	main.ResetJSONOut(t)
	value := "info"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/env") {
			main.WriteJSONTest(w, api.AppEnvListResponse{Env: []api.AppEnvResponse{{Key: "LOG_LEVEL", Value: &value}}, Count: 1, Quota: 50})
			return
		}
		main.WriteJSONTest(w, api.AppSecretListResponse{Quota: 25})
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.Run([]string{"--json", "env", "list", "--app", "hello", "--scope", "default"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(stdout.String(), `"plain_variables"`) || !strings.Contains(stdout.String(), `"LOG_LEVEL"`) {
		t.Fatalf("stdout lacks plain_variables: %s", stdout.String())
	}
}

// `env unset --plain` removes readable variables through /env.
func TestEnvUnsetPlain(t *testing.T) {
	main.ResetJSONOut(t)
	got := plainEnvServer(t)
	if code := main.Run([]string{"env", "unset", "--app", "hello", "--scope", "default", "--plain", "LOG_LEVEL"}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if want := "DELETE /v1/apps/hello/env/LOG_LEVEL"; len(*got) != 1 || (*got)[0] != want {
		t.Fatalf("requests %v, want [%s]", *got, want)
	}
}
