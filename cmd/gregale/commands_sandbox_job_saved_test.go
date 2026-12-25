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
			out = watch
		case "GET " + trigger:
			out = watch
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

	calls = nil
	for _, args := range []string{
		"definition set ci --file " + write("source.json", `{"version":1,"source":".","command":["make"]}`),
		"definition set ci --file " + write("repo.json", `{"version":1,"repository":"acme/api","command":["make"]}`),
		"definition set ci", "definition set Bad_Name --file " + file, "definition run ci", "definition run ci --repo acme/api --snapshot x",
		"trigger set ci", "trigger set ci --repo acme/api --base release/*", "trigger set ci --repo acme/api --no-pull-requests", "trigger get", "trigger get ci --repo acme/api", "trigger enable ci",
	} {
		if code := main.Run(append([]string{"sandbox", "job"}, strings.Fields(args)...)); code == 0 {
			t.Errorf("accepted %q", args)
		}
	}
	if len(calls) != 0 {
		t.Errorf("refused commands sent %v", calls)
	}
}
