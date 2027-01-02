package main

// adr: 20261229103500
import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func teamRolesServer(t *testing.T, serve http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(serve)
	t.Cleanup(srv.Close)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test")
}

func TestAgentTeamRoleCommands(t *testing.T) {
	var fill api.FillAgentTeamRoleRequest
	teamRolesServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/docs/agent-teams/notes/roles":
			_ = json.NewEncoder(w).Encode(api.AgentTeamRoleList{Items: []api.AgentTeamRole{{Role: "tester", Kind: "key", Name: "Fix Bot", Usable: true},
				{Role: "second"}, {Role: "third", Kind: "profile", Name: "dana"}, {Role: "old", Kind: "key", Name: "x", Usable: true, Undeclared: true}}})
		case "PUT /v1/apps/docs/agent-teams/notes/roles/tester":
			if err := json.NewDecoder(r.Body).Decode(&fill); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(api.AgentTeamRole{Role: "tester", Kind: "key", Name: "Fix Bot", Usable: true})
		case "DELETE /v1/apps/docs/agent-teams/notes/roles/tester":
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	for _, tc := range []struct {
		args string
		ok   bool
		want []string
		fill api.FillAgentTeamRoleRequest
	}{
		{"role list notes --app docs", true, []string{"Fix Bot", "ready", "open", "no longer works", "not in the released team"}, api.FillAgentTeamRoleRequest{}},
		{"invite notes --app docs --role tester --key k1", true, []string{"Fix Bot fills the role tester", "agent team serve notes --app docs -- "}, api.FillAgentTeamRoleRequest{KeyID: "k1"}},
		{"join notes --app docs --role tester", true, []string{"--as tester"}, api.FillAgentTeamRoleRequest{Self: true}},
		{"revoke notes --app docs --role tester", true, []string{"tester is open"}, api.FillAgentTeamRoleRequest{}},
		{"invite notes --app docs --role tester", false, nil, api.FillAgentTeamRoleRequest{}},
		{"join notes --app docs", false, nil, api.FillAgentTeamRoleRequest{}},
		{"serve notes --app docs", false, nil, api.FillAgentTeamRoleRequest{}},
		{"serve notes --app docs --as second -- true", false, nil, api.FillAgentTeamRoleRequest{}},
	} {
		fill = api.FillAgentTeamRoleRequest{}
		var out bytes.Buffer
		old := osStdout
		osStdout = &out
		code := cmdAgentTeam(strings.Fields(tc.args))
		osStdout = old
		if (code == 0) != tc.ok || fill != tc.fill {
			t.Fatalf("%s: exit %d, sent %+v: %s", tc.args, code, fill, out.String())
		}
		for _, want := range tc.want {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("%s: no %q in %s", tc.args, want, out.String())
			}
		}
	}
}

// The worker looks only at its team's missions, oldest first, goes on after a
// mission that refuses it, and stops when it is told to.
func TestAgentTeamServe(t *testing.T) {
	const older, newer = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	team := &api.AgentMissionTeam{App: "docs", Name: "notes"}
	var claims []string
	settled := ""
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	teamRolesServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/agent-missions":
			if settled != "" {
				cancel()
			}
			if r.URL.Query().Get("state") != "open" {
				t.Errorf("state %q", r.URL.Query().Get("state"))
			}
			if r.URL.Query().Get("before") == "" {
				_ = json.NewEncoder(w).Encode(api.AgentMissionList{NextBefore: newer, Items: []api.AgentMission{{ID: runMission},
					{ID: runMission, Team: &api.AgentMissionTeam{App: "other", Name: "notes"}}, {ID: newer, Team: team}}})
				return
			}
			_ = json.NewEncoder(w).Encode(api.AgentMissionList{Items: []api.AgentMission{{ID: older, Team: team}}})
		case "POST /v1/agent-missions/" + older + "/claims":
			claims = append(claims, "older")
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentMissionBudgetReached, "Mission budget reached", "spent"))
		case "POST /v1/agent-missions/" + newer + "/claims":
			claims = append(claims, "newer")
			_ = json.NewEncoder(w).Encode(api.AgentMissionTaskClaimResponse{Claim: &api.AgentMissionTaskHold{Token: "tok",
				Task: api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 2, Title: "Test it", State: "claimed", ClaimNumber: 1}}}})
		case "GET /v1/agent-missions/" + newer + "/tasks/2/messages":
			_ = json.NewEncoder(w).Encode(api.AgentMissionTaskMessageList{})
		case "GET /v1/agent-missions/" + newer + "/tasks/2":
			_ = json.NewEncoder(w).Encode(api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 2, State: "claimed", ClaimNumber: 1}})
		case "POST /v1/agent-missions/" + newer + "/tasks/2/complete":
			settled = "complete"
			_ = json.NewEncoder(w).Encode(api.AgentMissionTaskDetail{AgentMissionTask: api.AgentMissionTask{Number: 2, State: "done"}})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	})
	client, err := authedClient()
	if err != nil {
		t.Fatal(err)
	}
	code := serveTeam(ctx, client, teamWorker{app: "docs", team: "notes", command: []string{"true"}, poll: time.Millisecond,
		flags: missionTaskFlags{lease: time.Minute}})
	if code != 0 || settled != "complete" || strings.Join(claims, " ") != "older newer" {
		t.Fatalf("exit %d, settled %q, claims %v", code, settled, claims)
	}
}
