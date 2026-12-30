// adr: 20261223224611
package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobDefinitionAndTriggerCLI(t *testing.T) {
	const definition = "/v1/sandbox-job-definitions/ci"
	const trigger = definition + "/trigger"
	const jobID = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	ref := api.SandboxJobDefinitionRef{Name: "ci", Revision: 3}
	saved := api.SandboxJobDefinition{SandboxJobDefinitionRef: ref, Spec: api.CreateSandboxJobRequest{Command: []string{"make", "test"}}}
	watch := api.SandboxJobTrigger{Repository: "acme/api", InstallationID: 7, BaseBranches: []string{"main", "release"}, PushBranches: []string{"main"}}
	answer := watch
	var unprotected, unchecked []string
	var calls []string
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		var out any
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/sandbox-job-definitions":
			out = api.SandboxJobDefinitionList{Items: []api.SandboxJobDefinitionRef{ref}, Drafts: []api.SandboxJobDefinitionRef{{Name: "ci", Revision: 4}}}
		case "PUT " + definition:
			var spec api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&spec); err != nil || !reflect.DeepEqual(spec.Command, saved.Spec.Command) {
				t.Errorf("saved %+v, %v", spec, err)
			}
			out = saved
		case "GET " + definition:
			out = saved
		case "POST " + definition + "/run":
			var run api.SandboxJobDefinitionRun
			if err := json.NewDecoder(r.Body).Decode(&run); err != nil || run.Repository != "acme/api" || run.Ref != "main" || run.Revision != 2 ||
				r.Header.Get("Idempotency-Key") != "same-run" {
				t.Errorf("ran %+v, %v", run, err)
			}
			w.WriteHeader(http.StatusAccepted)
			out = api.SandboxJob{ID: jobID, State: api.SandboxJobQueued, Repository: "acme/api"}
		case "PUT " + trigger:
			var got api.SandboxJobTrigger
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, watch) {
				t.Errorf("trigger %+v, %v", got, err)
			}
			out = api.SandboxJobTriggerResult{SandboxJobTrigger: answer, UnprotectedBranches: unprotected, UncheckedBranches: unchecked}
		case "GET " + trigger:
			out = answer
		case "DELETE " + trigger, "DELETE " + definition:
			w.WriteHeader(http.StatusNoContent)
			return
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	dir := t.TempDir()
	write := func(name, body string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file := write("job.json", `{"version":1,"command":["make","test"]}`)
	for _, tc := range []struct{ args, call, want string }{
		{"definition set ci --file " + file, "PUT " + definition, "Saved ci revision 3"},
		{"definition list", "GET /v1/sandbox-job-definitions", "draft"},
		{"definition get ci --revision 3", "GET " + definition + "?revision=3", `Command: ["make" "test"]`},
		{"definition run ci --repo acme/api --ref main --revision 2 --detach --key same-run", "POST " + definition + "/run", jobID},
		{"trigger set ci --repo acme/api --install-id 7 --base main --base release --push main", "PUT " + trigger, "Gregale / ci (push)"},
		{"trigger get ci", "GET " + trigger, "in acme/api into main, release"},
		{"trigger delete ci", "DELETE " + trigger, "no longer runs"},
		{"definition delete ci", "DELETE " + definition, "Deleted ci"},
	} {
		calls = nil
		stdout.Reset()
		stderr.Reset()
		code := main.Run(append([]string{"sandbox", "job"}, strings.Fields(tc.args)...))
		if code != 0 || !reflect.DeepEqual(calls, []string{tc.call}) || !strings.Contains(stdout.String(), tc.want) {
			t.Errorf("%s: exit %d, calls %v, output %s %s", tc.args, code, calls, stdout, stderr)
		}
	}

	next := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
	watch = api.SandboxJobTrigger{Repository: "acme/api", SkipPullRequests: true, Schedule: &api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "Europe/Istanbul", Branch: "main"}}
	answer = watch
	answer.Schedule = &api.SandboxJobSchedule{Cron: "0 3 * * *", Timezone: "Europe/Istanbul", Branch: "main", NextRunAt: &next, LastError: "missed"}
	stdout.Reset()
	if code := main.Run([]string{"sandbox", "job", "trigger", "set", "ci", "--repo", "acme/api", "--no-pull-requests",
		"--schedule", "0 3 * * *", "--schedule-branch", "main", "--timezone", "Europe/Istanbul"}); code != 0 ||
		!strings.Contains(stdout.String(), "Gregale / ci (schedule)\nNext run: 2026-12-26T00:00:00Z\nThe last due run has not started: missed") {
		t.Errorf("schedule: exit %d, output %s %s", code, stdout, stderr)
	}

	watch = api.SandboxJobTrigger{Repository: "acme/api", Matrix: api.SandboxJobMatrix{"NODE": {"20", "22"}, "SHARD": {"1", "2"}}}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --matrix SHARD=1,2 --matrix NODE=20,22")); code != 0 ||
		!strings.Contains(stdout.String(), "starts 4 jobs, with a Check for each: NODE=20,SHARD=1 | NODE=20,SHARD=2 | NODE=22,SHARD=1 | NODE=22,SHARD=2") {
		t.Errorf("matrix: exit %d, output %s %s", code, stdout, stderr)
	}

	watch = api.SandboxJobTrigger{Repository: "acme/api", MergeResult: true}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --merge-result")); code != 0 || !strings.Contains(stdout.String(), "as merged into its base branch") {
		t.Errorf("merge result: exit %d, output %s %s", code, stdout, stderr)
	}

	watch = api.SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipFailureEmail: true}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --push main --no-failure-email")); code != 0 || !strings.Contains(stdout.String(), "sends no email") {
		t.Errorf("no failure email: exit %d, output %s %s", code, stdout, stderr)
	}

	watch = api.SandboxJobTrigger{Repository: "acme/api", PushBranches: []string{"main"}, SkipPullRequests: true, AllowSecrets: true}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --push main --no-pull-requests --allow-secrets")); code != 0 || !strings.Contains(stdout.String(), "protect the branches in GitHub") {
		t.Errorf("allow secrets: exit %d, output %s %s", code, stdout, stderr)
	}
	if strings.Contains(stderr.String(), "GitHub") {
		t.Errorf("warned about protected branches: %s", stderr)
	}
	unprotected, unchecked = []string{"main"}, []string{"next"}
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --push main --no-pull-requests --allow-secrets")); code != 0 ||
		!strings.Contains(stderr.String(), "GitHub does not protect main. Everyone who can write to acme/api") || !strings.Contains(stderr.String(), "whether GitHub protects next") {
		t.Errorf("unprotected branch: exit %d, output %s %s", code, stdout, stderr)
	}
	unprotected, unchecked = nil, nil

	watch = api.SandboxJobTrigger{Repository: "acme/api", Changes: &api.SandboxChanges{Include: []string{"web/**", "package.json"}, Exclude: []string{"**/*.md"}}}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --paths web/** --paths package.json --paths-ignore **/*.md")); code != 0 ||
		!strings.Contains(stdout.String(), "only when they change web/**, package.json except **/*.md; otherwise the Check passes") {
		t.Errorf("paths: exit %d, output %s %s", code, stdout, stderr)
	}

	watch = api.SandboxJobTrigger{Repository: "acme/api", Workflow: "checks"}
	answer = watch
	stdout.Reset()
	if code := main.Run(strings.Fields("sandbox job trigger set ci --repo acme/api --workflow checks")); code != 0 || !strings.Contains(stdout.String(), "starts the pipeline checks") {
		t.Errorf("workflow: exit %d, output %s %s", code, stdout, stderr)
	}

	calls = nil
	for _, args := range []string{
		"definition set ci --file " + write("source.json", `{"version":1,"source":".","command":["make"]}`),
		"definition set ci --file " + write("repo.json", `{"version":1,"repository":"acme/api","command":["make"]}`),
		"definition set ci", "definition set Bad_Name --file " + file, "definition run ci", "definition run ci --repo acme/api --snapshot x",
		"trigger set ci", "trigger set ci --repo acme/api --base release/*", "trigger set ci --repo acme/api --no-pull-requests", "trigger set ci --repo acme/api --schedule-branch main", "trigger set ci --repo acme/api --timezone UTC",
		"trigger set ci --repo acme/api --paths /web", "trigger set ci --repo acme/api --merge-result --workflow checks", "trigger set ci --repo acme/api --no-failure-email", "trigger set ci --repo acme/api --push main --allow-secrets", "trigger set ci --repo acme/api --paths web/** --workflow checks", "trigger set ci --repo acme/api --matrix NODE", "trigger set ci --repo acme/api --matrix NODE=20 --workflow checks", "trigger set ci --repo acme/api --matrix NODE=", "trigger set ci --repo acme/api --matrix NODE=20 --matrix NODE=22",
		"trigger get", "trigger get ci --repo acme/api", "trigger enable ci",
	} {
		if code := main.Run(append([]string{"sandbox", "job"}, strings.Fields(args)...)); code == 0 {
			t.Errorf("accepted %q", args)
		}
	}
	if len(calls) != 0 {
		t.Errorf("refused commands sent %v", calls)
	}
}
