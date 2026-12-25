package agentcontexts_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

func TestHandlerNeedsAndProposals(t *testing.T) {
	st := openStore(t)
	srv := server(t, &agentcontexts.Handler{Store: st})
	base := srv.URL + "/v1/agent-context-packages"
	needs := srv.URL + "/v1/agent-context-needs"
	if resp, body := do(t, "POST", base+"/support/versions", tgz(t, map[string]string{"knowledge/refunds.md": "Refund policy: 30 days.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	if resp, body := doRun(t, "GET", base+"/support/versions/live/index", "task-1", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("index: %d %s", resp.StatusCode, body)
	}

	var need api.AgentContextNeed
	if resp, body := do(t, "POST", srv.URL+"/v1/agent-context-runs/task-1/needs", strings.NewReader(`{"topic":"refund policy","question":"How long?"}`), &need); resp.StatusCode != http.StatusCreated ||
		need.Status != api.AgentContextNeedAnsweredBySearch || len(need.Hits) == 0 {
		t.Fatalf("searched need: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", srv.URL+"/v1/agent-context-runs/task-1/needs", strings.NewReader(`{"topic":"Shipping","question":"Where to?"}`), &need); resp.StatusCode != http.StatusCreated ||
		need.Status != api.AgentContextNeedOpen {
		t.Fatalf("open need: %d %s", resp.StatusCode, body)
	}
	for name, tc := range map[string]struct {
		url, body string
		status    int
	}{
		"bad body":  {srv.URL + "/v1/agent-context-runs/task-1/needs", `{`, http.StatusBadRequest},
		"no topic":  {srv.URL + "/v1/agent-context-runs/task-1/needs", `{"question":"q"}`, http.StatusBadRequest},
		"bad run":   {srv.URL + "/v1/agent-context-runs/bad%20key/needs", `{"topic":"t","question":"q"}`, http.StatusNotFound},
		"no topic2": {needs + "/dismiss", `{"topic":"warranty"}`, http.StatusNotFound},
	} {
		if resp, body := do(t, "POST", tc.url, strings.NewReader(tc.body), nil); resp.StatusCode != tc.status {
			t.Errorf("%s: %d %s; want %d", name, resp.StatusCode, body, tc.status)
		}
	}
	var groups api.AgentContextNeedGroupList
	if resp, body := do(t, "GET", needs, nil, &groups); resp.StatusCode != http.StatusOK || len(groups.Groups) != 1 || groups.Groups[0].TopicKey != "shipping" {
		t.Fatalf("needs: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", needs+"?status=bogus", nil, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad status filter: %d", resp.StatusCode)
	}
	var ans api.AgentContextNeedAnswerResult
	if resp, body := do(t, "POST", needs+"/answer", strings.NewReader(`{"topic":"shipping","context":"support","path":"knowledge/shipping.md","answer":"US only."}`), &ans); resp.StatusCode != http.StatusCreated ||
		ans.Answered != 1 || ans.Version.Version != 2 || ans.Version.Live || ans.Proposal == "" {
		t.Fatalf("answer: %d %s", resp.StatusCode, body)
	}

	var p api.AgentContextProposal
	if resp, body := do(t, "POST", base+"/support/proposals", strings.NewReader(`{"run":"task-1","correction":"Refunds take 14 days now."}`), &p); resp.StatusCode != http.StatusCreated ||
		p.Status != api.AgentContextProposalReady || p.Version == nil {
		t.Fatalf("propose: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", base+"/support/proposals", strings.NewReader(`{"correction":"x","draft_with":"bbbbbbbb-0000-0000-0000-000000000001","model":"m"}`), nil); resp.StatusCode != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "agent_context_draft_with_unavailable") {
		t.Fatalf("draft_with of no integration: %d %s", resp.StatusCode, body)
	}
	var list api.AgentContextProposalList
	if resp, body := do(t, "GET", base+"/support/proposals", nil, &list); resp.StatusCode != http.StatusOK || len(list.Proposals) != 1 {
		t.Fatalf("list: %d %s", resp.StatusCode, body)
	}
	var got api.AgentContextProposal
	if resp, body := do(t, "GET", base+"/support/proposals/"+p.ID, nil, &got); resp.StatusCode != http.StatusOK || got.BaseRuns != 1 {
		t.Fatalf("get: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", base+"/support/proposals/"+p.ID+"/promote", nil, &got); resp.StatusCode != http.StatusOK ||
		got.Status != api.AgentContextProposalPromoted {
		t.Fatalf("promote: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(t, "POST", base+"/support/proposals/"+p.ID+"/discard", nil, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("discard promoted: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, "GET", base+"/support/proposals/nope", nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing proposal: %d", resp.StatusCode)
	}
}
