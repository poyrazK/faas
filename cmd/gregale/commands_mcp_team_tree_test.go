package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// ADR-20261026145832 tree names for consumer teams (ADR-20261209184216):
// `team update MEMBER --role R` and `--cap N` run today's role and cap,
// `team handoff MEMBER` runs transfer.
func TestMCPTeamTreeNames(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		raw, _ := json.Marshal(body)
		calls = append(calls, r.Method+" "+r.URL.Path+" "+string(raw))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/consumer-team/my-mcp/transfer" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"member":{"id":"m1","role":"admin"}}`))
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("GREGALE_CONSUMER_KEY", "ck_0123abcd_"+strings.Repeat("ab", 32))
	run := func(args ...string) (int, string) {
		main.ResetJSONOut(t)
		_, stderr, restore := main.SwapIO(t)
		code := main.Run(args)
		restore()
		return code, stderr()
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"mcp", "server", "team", "update", "m1", "--role", "admin", "--app", "my-mcp"}, `PATCH /v1/consumer-team/my-mcp/members/m1 {"role":"admin"}`},
		{[]string{"mcp", "server", "team", "update", "m1", "--cap", "500", "--app", "my-mcp"}, `PATCH /v1/consumer-team/my-mcp/members/m1 {"monthly_unit_cap":500}`},
		{[]string{"mcp", "server", "team", "handoff", "m1", "--app", "my-mcp"}, `POST /v1/consumer-team/my-mcp/transfer {"member_id":"m1"}`},
	} {
		calls = nil
		if code, errOut := run(tc.args...); code != 0 || len(calls) != 1 || calls[0] != tc.want {
			t.Errorf("%v = %d %q; calls %q, want %q", tc.args, code, errOut, calls, tc.want)
		}
	}
}
