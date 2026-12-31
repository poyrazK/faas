// adr: 20261225190000
package api_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParseGitHubAgentComment(t *testing.T) {
	for _, tc := range []struct{ body, agent, request string }{
		{"@gregale triage fix the second point too", "triage", "fix the second point too"},
		{"  @Gregale  pr-review\r\n\r\nlook at:\n- a\n- b\n", "pr-review", "look at:\n- a\n- b"},
		{"@gregale triage {{input}}", "triage", "{{input}}"},
		{"@gregale triage", "", ""},
		{"@gregale repair", "", ""},
		{"@gregale repair this please", "", ""},
		{"@gregale Triage look", "", ""},
		{"@gregale/triage look", "", ""},
		{"thanks @gregale triage look", "", ""},
		{"> @gregale triage look", "", ""},
		{"", "", ""},
	} {
		agent, request, ok := api.ParseGitHubAgentComment(tc.body)
		if agent != tc.agent || request != tc.request || ok != (tc.agent != "") {
			t.Errorf("%q = %q %q %v", tc.body, agent, request, ok)
		}
	}
}

func TestGitHubPullRequestCommentEventValidate(t *testing.T) {
	good := func() api.GitHubPullRequestCommentEvent {
		return api.GitHubPullRequestCommentEvent{InstallationID: 7, Repository: api.GitHubEventRepository{FullName: "octo/api"},
			PullRequest: api.GitHubEventPullRequest{Number: 42, State: "open", Head: api.GitHubEventRef{SHA: strings.Repeat("a", 40)}, Base: api.GitHubEventRef{SHA: strings.Repeat("b", 40)}},
			Comment:     api.GitHubEventComment{ID: 1, Author: "ada", Agent: "triage", Request: "look"}}
	}
	if err := good().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*api.GitHubPullRequestCommentEvent){
		"no author":     func(e *api.GitHubPullRequestCommentEvent) { e.Comment.Author = "" },
		"repair":        func(e *api.GitHubPullRequestCommentEvent) { e.Comment.Agent = "repair" },
		"bad agent":     func(e *api.GitHubPullRequestCommentEvent) { e.Comment.Agent = "A B" },
		"blank request": func(e *api.GitHubPullRequestCommentEvent) { e.Comment.Request = " \n" },
		"NUL":           func(e *api.GitHubPullRequestCommentEvent) { e.Comment.Request = "a\x00" },
		"long request": func(e *api.GitHubPullRequestCommentEvent) {
			e.Comment.Request = strings.Repeat("a", api.GitHubEventRequestMaxBytes+1)
		},
		"closed":            func(e *api.GitHubPullRequestCommentEvent) { e.PullRequest.State = "closed" },
		"no installation":   func(e *api.GitHubPullRequestCommentEvent) { e.InstallationID = 0 },
		"short head commit": func(e *api.GitHubPullRequestCommentEvent) { e.PullRequest.Head.SHA = "abc" },
	} {
		e := good()
		edit(&e)
		if err := e.Validate(); !errors.Is(err, api.ErrGitHubEventInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAgentCommentTrigger(t *testing.T) {
	trigger, err := api.NewAgentCommentTrigger("triage", 2, "acme/shop", api.AgentPullRequestFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.ValidateWorkflowDAG(trigger.Workflow, api.PlanHobby); err != nil {
		t.Fatal(err)
	}
	if got := string(trigger.Workflow.Trigger.Filter); trigger.Workflow.Name != "gregale.agent.triage.github-2" ||
		got != `{"data":{"comment":{"agent":"triage"},"pull_request":{"fork":false},"repository":{"full_name":"acme/shop"}}}` {
		t.Fatalf("%s %s", trigger.Workflow.Name, got)
	}
	if _, err := api.NewAgentCommentTrigger("repair", 1, "acme/shop", api.AgentPullRequestFilter{}); err == nil {
		t.Fatal("an agent named repair takes comments")
	}
	if _, err := api.NewAgentCommentTrigger("triage", 1, "acme", api.AgentPullRequestFilter{}); err == nil {
		t.Fatal("a repository without an owner")
	}
}
