package main

// adr: 20261229103500
import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAgentTeamCommands(t *testing.T) {
	var body api.StartAgentTeamRequest
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/docs/agent-teams":
			_ = json.NewEncoder(w).Encode(api.AgentTeamList{Items: []api.AgentTeam{{Name: "notes", Version: 3, Definition: api.AgentTeamDefinition{BudgetCents: 500,
				Members: []api.AgentTeamMember{{Agent: "lead"}, {Agent: "writer"}}, Tasks: make([]api.AgentTeamTask, 2),
				Triggers: []api.AgentTrigger{{Kind: api.AgentTriggerSchedule}, {Kind: api.AgentTriggerGitHub}},
				Deliver:  []api.AgentTeamDelivery{{Type: api.AgentDeliveryBucket}, {Type: api.AgentDeliveryEmail}}}}}})
		case "POST /v1/apps/docs/agent-teams/notes/missions":
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			raw, _ := io.ReadAll(r.Body)
			body = api.StartAgentTeamRequest{}
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(api.AgentMission{ID: runMission, Title: "v2", State: "open", BudgetCents: 250,
				Team: &api.AgentMissionTeam{App: "docs", Name: "notes", Version: 3, ResultTask: 2, Inputs: body.Inputs,
					Trigger: api.AgentTriggerGitHub, PullRequest: &api.AgentTeamPullRequest{Repository: "acme/app", Number: 7, Commit: "0123abc"},
					Deliveries: []api.AgentRunDelivery{{Type: api.AgentDeliveryGitHubCheck, State: api.AgentDeliveryDelivered, URL: "https://github.com/acme/app/runs/1"},
						{Type: api.AgentDeliveryEmail, State: api.AgentDeliverySkipped, Outcome: &api.AgentRunOutcome{Code: "no_agent_run", Message: "a person did it"}}}}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test")
	inputs := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(inputs, []byte(`{"tag":"v2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		code int
		want []string
	}{
		{[]string{"list", "--app", "docs"}, 0, []string{"notes", "v3", "lead, writer", "schedule, github", "DELIVERS", "bucket, email", "$5.00"}},
		{[]string{"run", "notes", "--app", "docs", "--input", "@" + inputs, "--budget", "2.50", "--title", "v2"}, 0,
			[]string{runMission, "Team notes v3 of docs, result from #2", "pull request acme/app#7 at 0123abc", `{"tag":"v2"}`, "mission watch " + runMission,
				"github_check: delivered https://github.com/acme/app/runs/1", "email: skipped (no_agent_run) a person did it"}},
		{[]string{"run", "notes", "--app", "docs", "--budget", "0"}, 1, nil},
		{[]string{"run", "--app", "docs"}, 1, nil},
		{[]string{"list"}, 1, nil},
		{nil, 1, nil},
	} {
		var out bytes.Buffer
		old := osStdout
		osStdout = &out
		code := cmdAgentTeam(tc.args)
		osStdout = old
		if (code == 0) != (tc.code == 0) {
			t.Fatalf("%v: exit %d: %s", tc.args, code, out.String())
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("%v: no %q in %s", tc.args, want, out.String())
			}
		}
	}
	if len(keys) != 1 || keys[0] == "" || body.BudgetCents != 250 || body.Title != "v2" || string(body.Inputs) != `{"tag":"v2"}` {
		t.Fatalf("keys %v, body %+v", keys, body)
	}
}

func TestValidateAgentTeams(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"gregale.yaml": "agents:\n  - {name: writer, prompt: agents/writer.md, harness: {preset: codex}}\n" +
			"teams:\n  - name: notes\n    budget_usd: 5\n    triggers: [{schedule: \"0 6 * * 1\"}]\n    deliver: [{type: email}]\n    members: [{agent: writer}, {agent: editor, shared: true}]\n    tasks:\n" +
			"      - {key: write, agent: writer, brief: teams/write.md}\n" +
			"      - {key: check, agent: editor, brief: teams/check.md, reviews: write, approve: {pointer: /ok, equals: true}}\n",
		"agents/writer.md": "Write", "teams/write.md": "Write it", "teams/check.md": "Check it",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := validateAgentSource(t.Context(), dir, api.PlanPro, "")
	if err != nil || len(report.Teams) != 1 || report.Teams[0].Name != "notes" || report.Teams[0].Tasks != 2 || report.Teams[0].Result != "write" ||
		strings.Join(report.Teams[0].Triggers, " ") != "schedule" || strings.Join(report.Teams[0].Deliver, " ") != "email" ||
		strings.Join(report.Teams[0].Members, " ") != "writer editor" {
		t.Fatalf("report %+v, %v", report, err)
	}
	if err := os.Remove(filepath.Join(dir, "teams/check.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := validateAgentSource(t.Context(), dir, api.PlanPro, ""); err == nil || !strings.Contains(err.Error(), "teams.notes") {
		t.Fatal(err)
	}
}
