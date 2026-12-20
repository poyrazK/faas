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
