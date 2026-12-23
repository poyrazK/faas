package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261219224215 §3 — `gregale resume` without a URL lists the server's
// unfinished deploy work and the first deploys reviewed on this machine, each
// with the command that continues it.
func TestResumeListsUnfinishedWork(t *testing.T) {
	now := time.Now().UTC()
	const runID = "0123456789abcdef0123456789abcdef"
	server := api.UnfinishedWork{Items: []api.UnfinishedItem{
		{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "op.sig", App: "git-preview-abc", Status: "verified", UpdatedAt: now.Add(-time.Minute),
			Summary: "First Git deploy of https://github.com/acme/api: review public activation",
			Next:    api.UnfinishedNext{Action: api.UnfinishedActionActivateProduction, Label: "Review public activation", Arguments: map[string]bool{"activate_production": true}}},
		{Kind: api.UnfinishedKindRelease, DeploymentID: "dep-staged", App: "web", Status: "staged", UpdatedAt: now.Add(-2 * time.Minute),
			Summary: "Release dep-stag of web is staged at 0% traffic", Next: api.UnfinishedNext{Action: api.UnfinishedActionPromote, Label: "Promote the staged release"}},
		{Kind: "future_kind", Status: "x", UpdatedAt: now.Add(-time.Hour), Summary: "Something new", Next: api.UnfinishedNext{Action: "later"}},
		{Kind: api.UnfinishedKindReleaseApproval, DeploymentID: "dep-held", App: "web", Status: "waiting", UpdatedAt: now.Add(-3 * time.Hour),
			Summary: "Release dep-held of web is waiting for 1 more approval",
			Next:    api.UnfinishedNext{Action: api.UnfinishedActionApprove, Label: "Approve or reject the release", URL: "https://gregale.dev/dashboard/releases/dep-held/approval"}},
		{Kind: api.UnfinishedKindEnvironmentPromotion, ID: "promo-1", Project: "shop", Environment: "production", Status: "failed", UpdatedAt: now.Add(-4 * time.Hour),
			Summary: "Promotion staging → production of shop failed", Next: api.UnfinishedNext{Action: api.UnfinishedActionInspect}},
		{Kind: api.UnfinishedKindAgentApproval, ID: "req-1", Status: "pending", UpdatedAt: now.Add(-5 * time.Hour),
			Summary: "Claude asks to POST /v1/apps", Next: api.UnfinishedNext{Action: api.UnfinishedActionApprove, URL: "https://gregale.dev/approve/req-1"}},
		{Kind: api.UnfinishedKindScheduledRelease, ID: "sched-1", DeploymentID: "dep-later", App: "web", Status: "scheduled", UpdatedAt: now.Add(-6 * time.Hour),
			Summary: "Release dep-late of web is scheduled", Next: api.UnfinishedNext{Action: api.UnfinishedActionWait}},
	}}
	for _, test := range []struct {
		name, stdin string
		args        []string
		empty       bool
		stdout      []string
	}{
		{name: "non-interactive list", args: []string{"--non-interactive", "resume"}, stdout: []string{
			"gregale preview first run --resume op.sig --activate-production",
			"gregale release traffic promote --app web --deployment dep-staged",
			"gregale start --resume " + runID,
			"First deploy of /src/app as my-app",
			"gregale resume --json",
			"gregale release approval status dep-held --app web",
			"https://gregale.dev/dashboard/releases/dep-held/approval",
			"gregale environment status shop promo-1 --to production",
			"gregale mcp connection status",
			"https://gregale.dev/approve/req-1",
			"gregale release schedule list",
		}},
		{name: "json", args: []string{"--json", "resume"}, stdout: []string{`"run_id": "` + runID + `"`, `"local": true`, `"kind": "release"`, `"command": "gregale release traffic promote --app web --deployment dep-staged"`}},
		{name: "a promotion is printed, never run", stdin: "2\n", args: []string{"resume"}, stdout: []string{"Unfinished deploy work", "Next: gregale release traffic promote --app web --deployment dep-staged"}},
		{name: "nothing unfinished", args: []string{"resume"}, empty: true, stdout: []string{"No unfinished deploy work"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := main.StartTestEnvironment(t)
			main.PipeStdin(t, test.stdin)
			srv := main.StartTestAPI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/unfinished" || r.Method != http.MethodGet {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if test.empty {
					main.WriteJSONTest(w, api.UnfinishedWork{Items: []api.UnfinishedItem{}})
					return
				}
				main.WriteJSONTest(w, server)
			})
			if !test.empty {
				writeFirstDeployRun(t, runID, srv.URL, now.Add(10*time.Minute))
				// An expired review stays hidden.
				writeFirstDeployRun(t, strings.Repeat("1", 32), srv.URL, now.Add(-time.Minute))
			}
			if code := main.Run(test.args); code != 0 {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, stdout, stderr())
			}
			for _, want := range test.stdout {
				if !strings.Contains(stdout.String(), want) {
					t.Errorf("stdout lacks %q:\n%s", want, stdout)
				}
			}
			if strings.Contains(stdout.String(), strings.Repeat("1", 32)) {
				t.Error("listed an expired first deploy")
			}
		})
	}
}

func writeFirstDeployRun(t *testing.T, id, apiBase string, expires time.Time) {
	t.Helper()
	dir := filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "first-deploy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{
		"run_id": id, "account_id": "acct-1", "api_base": apiBase, "source": "/src/app",
		"source_digest": "sha256:x", "app": "my-app", "expires_at": expires,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}
