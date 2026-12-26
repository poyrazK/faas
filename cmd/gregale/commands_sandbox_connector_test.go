package main_test

// adr: 20261226073706 — `gregale sandbox connector` registers connectors, and
// `--connector` names their services on a session.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func serveConnectors(t *testing.T) *[]string {
	t.Helper()
	calls := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		*calls = append(*calls, r.Method+" "+r.URL.Path+" "+strings.TrimSpace(string(body)))
		switch r.Method {
		case http.MethodPost:
			_, _ = io.WriteString(w, `{"name":"office","state":"disconnected","token":"gsc_secret"}`)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = io.WriteString(w, `{"connectors":[{"name":"office","state":"connected","processes":2,"services":["db","wiki"]}]}`)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	return calls
}

func TestSandboxConnectorCommands(t *testing.T) {
	calls := serveConnectors(t)
	run := func(args ...string) (int, string) {
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox", "connector"}, args...))
		restore()
		return code, out.String()
	}
	if code, out := run("create", "office"); code != 0 || !strings.Contains(out, "gsc_secret") {
		t.Fatalf("create: exit %d\n%s", code, out)
	}
	if code, out := run("list"); code != 0 || !strings.Contains(out, "connected") || !strings.Contains(out, "db, wiki") {
		t.Fatalf("list: exit %d\n%s", code, out)
	}
	if code, out := run("rm", "office"); code != 0 {
		t.Fatalf("rm: exit %d\n%s", code, out)
	}
	want := `POST /v1/sandbox-connectors {"name":"office"}|GET /v1/sandbox-connectors |DELETE /v1/sandbox-connectors/office `
	if got := strings.Join(*calls, "|"); got != want {
		t.Fatalf("calls = %s", got)
	}
}

func TestSandboxConnectorRunRefusesBeforeDialling(t *testing.T) {
	calls := serveConnectors(t)
	token := "gsc_" + strings.Repeat("A", 43)
	for name, tc := range map[string]struct {
		token string
		args  []string
	}{
		"no service":  {token, nil},
		"bad service": {token, []string{"--service", "db"}},
		"no token":    {"", []string{"--service", "db=127.0.0.1:5432"}},
		"an API key":  {"fp_test_x", []string{"--service", "db=127.0.0.1:5432"}},
	} {
		t.Setenv("GREGALE_CONNECTOR_TOKEN", tc.token)
		if code := main.Run(append([]string{"sandbox", "connector", "run"}, tc.args...)); code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}
	t.Setenv("GREGALE_CONNECTOR_TOKEN", token)
	t.Setenv("FAAS_API", "http://api.example.com")
	if code := main.Run([]string{"sandbox", "connector", "run", "--service", "db=127.0.0.1:5432"}); code == 0 {
		t.Error("the token would go out in the clear")
	}
	if len(*calls) != 0 {
		t.Errorf("calls = %v", *calls)
	}
}
