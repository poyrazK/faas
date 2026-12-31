package main_test

// adr: 20261225220552 — `gregale sandbox preview domain` prints the DNS
// records to publish and what is still missing.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestSandboxPreviewDomainCommands(t *testing.T) {
	const pending = `{"domain":"preview.theirs.com","state":"pending","verified":false,"created_at":"2026-12-26T00:00:00Z","warning":"cookies are shared",
"records":[{"type":"TXT","name":"_faas-verify.preview.theirs.com","value":"tok","purpose":"proves you own the domain","ok":true},
{"type":"CNAME","name":"*.preview.theirs.com","value":"edge.gregale.dev","purpose":"sends previews to Gregale","ok":false}]}`
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls = append(calls, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+string(body)))
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-preview-domains":
			_, _ = io.WriteString(w, `{"items":[`+pending+`]}`)
		default:
			_, _ = io.WriteString(w, pending)
		}
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
	for _, tc := range []struct {
		args []string
		call string
		want string
	}{
		{[]string{"list"}, "GET /v1/sandbox-preview-domains", "preview.theirs.com  pending"},
		{[]string{"add", "preview.theirs.com"}, `POST /v1/sandbox-preview-domains {"domain":"preview.theirs.com"}`, "missing CNAME *.preview.theirs.com -> edge.gregale.dev"},
		{[]string{"get", "preview.theirs.com"}, "GET /v1/sandbox-preview-domains/preview.theirs.com", "Warning: cookies are shared."},
		{[]string{"verify", "preview.theirs.com"}, "POST /v1/sandbox-preview-domains/preview.theirs.com/verify", "ok      TXT"},
		{[]string{"remove", "preview.theirs.com"}, "DELETE /v1/sandbox-preview-domains/preview.theirs.com", "Removed preview.theirs.com"},
	} {
		calls = nil
		out, restore := main.CaptureStdout(t)
		code := main.Run(append([]string{"sandbox", "preview", "domain"}, tc.args...))
		restore()
		if code != 0 || len(calls) != 1 || calls[0] != tc.call || !strings.Contains(out.String(), tc.want) {
			t.Errorf("%v: exit %d, calls %q\n%s", tc.args, code, calls, out)
		}
	}
	calls = nil
	for _, bad := range [][]string{{}, {"add"}, {"get"}, {"list", "x"}, {"rename", "x"}} {
		if code := main.Run(append([]string{"sandbox", "preview", "domain"}, bad...)); code != 1 || len(calls) != 0 {
			t.Errorf("%v: exit %d, calls %q", bad, code, calls)
		}
	}
}
