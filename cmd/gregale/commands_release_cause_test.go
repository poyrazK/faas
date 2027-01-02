package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20270101150000
func TestReleaseCauseCommand(t *testing.T) {
	sha := strings.Repeat("a", 40)
	cause := api.ReleaseCause{App: "shop", DeploymentID: "0f8fad5b-d9cb-469f-a165-70867728950e", Revision: 42, Status: api.ReleaseCauseLikely, RolledBack: true,
		Reason: "5xx 12%", Summary: "Likely pull request #128.", Failures: []api.ReleaseCauseFailure{{Kind: api.ReleaseCauseFailingRoute, Route: "GET /orders", Title: "GET /orders", Requests: 200, ServerErrors: 31}},
		Suspects: []api.ReleaseCauseSuspect{{CommitSHA: sha, PullRequest: 128, Title: "Add \x1b[31mgift cards", URL: "https://github.com/acme/shop/pull/128", Confidence: "high",
			Evidence: []api.ReleaseCauseEvidence{{Kind: api.ReleaseCauseErrorLine, Detail: "changed line 42 of src/orders.js"}}}}}
	reverted := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/deployments/" + cause.DeploymentID + "/release-cause":
			_ = json.NewEncoder(w).Encode(cause)
		case "POST /v1/deployments/" + cause.DeploymentID + "/release-cause/revert":
			var req api.OpenReleaseRevertRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			reverted = req.CommitSHA
			_ = json.NewEncoder(w).Encode(api.ReleaseRevert{CommitSHA: req.CommitSHA, PullRequest: 130, URL: "https://github.com/acme/shop/pull/130", BaseBranch: "main"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "t")
	run := func(want int, args ...string) string {
		t.Helper()
		reverted = ""
		code, out, errOut := runCLI(t, append([]string{"release", "cause", cause.DeploymentID}, args...)...)
		if code != want {
			t.Fatalf("release cause %v = %d\n%s%s", args, code, out, errOut)
		}
		return out + errOut
	}
	out := run(0)
	for _, want := range []string{"rolled back: 5xx 12%", "#128", "changed line 42", "31 of 200 requests failed", "--open-revert"} {
		if !strings.Contains(out, want) {
			t.Errorf("output misses %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[31m") {
		t.Error("a commit's text reached the terminal unescaped")
	}
	if out = run(0, "--open-revert"); reverted != sha || !strings.Contains(out, "#130") || !strings.Contains(out, "Nothing is merged") {
		t.Errorf("revert of the likely change = %q\n%s", reverted, out)
	}
	if run(0, "--open-revert", "--commit", sha[:8]); reverted != sha {
		t.Errorf("revert by short ID = %q", reverted)
	}
	cause.Status = api.ReleaseCauseUnclear
	if run(1, "--open-revert"); reverted != "" {
		t.Error("an unclear cause was reverted without a name")
	}
	run(1, "--commit", sha) // --commit alone asks for nothing
}
