package journeys

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// Agent run tools: the capability gateway's policy, approvals and taint rule
// (ADR-20261027090016 amendments 1, 2, 4 and 5) against a deployed Gregale.
//
// Each run is the codex preset with its command replaced by a short script
// that makes the tool calls the journey names, one after another, and writes
// what each answered to result.json. No model runs, so nothing is spent on AI
// and the calls never vary. The only tool used is gregale_browse, on the
// suite's probe app. Naming it in the policy's `sensitive` list puts it under
// the taint rule, so the browser, sandbox and desktop tools can stay off.
//
// Runs go one at a time: each holds one of the plan's concurrent agent runs
// and its page load another, and Hobby has two.

// agentToolsTimeoutSec leaves an approval room to be decided before the run's
// deadline, within Hobby's 300 s limit.
const agentToolsTimeoutSec = 280

// agentToolsRunWait bounds a run from admission to its end, queueing included.
const agentToolsRunWait = 8 * time.Minute

const browseTool = "gregale_browse"

// agentToolsScript is the run's harness: `python3 -c SCRIPT EVENT RESULT`.
// EVENT holds {"calls": [{"name", "arguments"}]}. A held call answers only
// once it is decided, so requests have no short timeout. {prompt} must not
// appear here: agentd substitutes it in every argument.
const agentToolsScript = `
import json, os, sys, urllib.request
url = os.environ["GREGALE_CAPABILITY_MCP_URL"]
def rpc(i, method, params):
    body = json.dumps({"jsonrpc": "2.0", "id": i, "method": method, "params": params}).encode()
    req = urllib.request.Request(url, body, {"Content-Type": "application/json",
        "Accept": "application/json, text/event-stream"})
    with urllib.request.urlopen(req, timeout=3700) as resp:
        out = json.load(resp)
    if "error" in out:
        raise SystemExit("%s: %s" % (method, out["error"]))
    return out["result"]
calls = json.load(open(sys.argv[1]))["calls"]
result = {"tools": [t["name"] for t in rpc(1, "tools/list", {})["tools"]], "calls": []}
for i, call in enumerate(calls):
    r = rpc(i + 2, "tools/call", call)
    text = "".join(c.get("text", "") for c in r["content"])
    result["calls"].append({"error": bool(r.get("isError")), "text": text[:4000]})
    print("call", i + 1, "error" if r.get("isError") else "ok", flush=True)
with open(sys.argv[2], "w") as f:
    json.dump(result, f)
`

type agentToolsJourney struct {
	tg      *target
	key     string
	name    string // the agent
	created bool
	page    string // the probe page the runs browse
	off     bool   // gregale_browse is switched off on this target
	tenant  string // the platform tenant runs are for, if any
}

// agentToolsResult is what the script wrote.
type agentToolsResult struct {
	Tools []string `json:"tools"`
	Calls []struct {
		Error bool   `json:"error"`
		Text  string `json:"text"`
	} `json:"calls"`
}

// TestAgentRunTools is a seller limiting what a hosted agent run may do: a
// tool in each mode, a call budget, approvals decided over the API, and the
// hold on acting calls once the run has read a web page.
func TestAgentRunTools(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentToolsJourney{tg: tg, name: tg.slug("run-tools")}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	_, base := tg.sharedProbe(t)
	j.page = base + "/?call="
	s := newStory(t)
	s.step("allow_within_budget", j.allowWithinBudget)
	if j.off {
		t.Skip("gregale_browse is switched off for agent runs on this target")
	}
	s.check("denied_tool_refused", j.deniedToolRefused)
	s.check("approve_then_deny", j.approveThenDeny)
	s.check("taint_holds_next_call", j.taintHoldsNextCall)
	s.check("taint_mode_deny_refuses", j.taintModeDenyRefuses)
	s.check("cancel_closes_approval", j.cancelClosesApproval)
}

// available skips unless the account may use agent runs.
func (j *agentToolsJourney) available(t *testing.T) {
	t.Helper()
	j.released(t, "agents")
	j.key = j.tg.scopedKey(t, "run-tools", "apps:read", "deploy:write")
}

// internalRoutes has a read route of each internal capability that has a
// journey. The object it names need not exist.
var internalRoutes = map[string]string{
	"agent-contexts": "/v1/agent-context-packages",
	"agent-offers":   "/v1/agent-offers",
	"agents-as-code": "/v1/agents/none/rollout",
	// agent-sdk adds no route: this one is of the capability it builds on.
	"agent-sdk": "/v1/agents/none/rollout",
}

// released skips the test unless the capability is on for the account. The
// feature list leaves out internal capabilities, whatever their flag says:
// hidden_capabilities names the ones that are off for the account. One in
// neither place is on, or unknown to this installation; only its API tells.
func (j *agentToolsJourney) released(t *testing.T, capability string) {
	t.Helper()
	doc := object(t, j.tg.ok(t, time.Minute, "feature", "list").stdout)
	for _, c := range asList(field(doc, "capabilities")) {
		if str(c, "key") != capability {
			continue
		}
		if str(c, "enabled") != "true" {
			t.Skipf("the %s capability is not enabled for this account: %s", capability, str(c, "unavailable_reason"))
		}
		return
	}
	if slices.Contains(asList(field(doc, "hidden_capabilities")), any(capability)) {
		t.Skipf("the %s capability is not released to this account", capability)
	}
	route, ok := internalRoutes[capability]
	if !ok {
		t.Fatalf("the feature list does not name %s; add a read route of it to internalRoutes", capability)
	}
	r := j.tg.apiCall(http.MethodGet, route, nil, j.tg.scopedKey(t, "released", "apps:read"))
	if r.err != nil {
		t.Fatalf("GET %s: %v", route, r.err)
	}
	if r.status == http.StatusNotFound && strings.Contains(string(r.body), "no such API route") {
		t.Skipf("this installation does not have the %s capability", capability)
	}
}

// deleteAgent cancels what a failed step left running, then deletes the
// agent, which is refused while a run is live.
func (j *agentToolsJourney) deleteAgent(t *testing.T) {
	if !j.created {
		return
	}
	var last httpResult
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(3 * time.Second) {
		last = j.tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name, nil, j.key)
		if last.status/100 == 2 || last.status == http.StatusNotFound {
			return
		}
		list := j.tg.apiCall(http.MethodGet, "/v1/agent-runs?agent="+j.name, nil, j.key)
		var page struct {
			Items []struct {
				ID         string     `json:"id"`
				FinishedAt *time.Time `json:"finished_at"`
			} `json:"items"`
		}
		_ = json.Unmarshal(list.body, &page)
		for _, run := range page.Items {
			if run.FinishedAt == nil {
				j.tg.apiCall(http.MethodDelete, "/v1/agent-runs/"+run.ID, nil, j.key)
			}
		}
	}
	t.Logf("agent %s is not deleted: %s", j.name, last)
}

// call is one gregale_browse of the probe, told apart by its query.
func (j *agentToolsJourney) call(n string) map[string]any {
	return map[string]any{"name": browseTool, "arguments": map[string]any{"url": j.page + n}}
}

// start stores policy as a new version of the agent, creating the agent
// first, and starts a run of it that makes calls in order.
func (j *agentToolsJourney) start(t *testing.T, policy map[string]any, untrusted bool, calls ...map[string]any) string {
	t.Helper()
	spec := map[string]any{
		"harness": map[string]any{"preset": "codex",
			"run": []string{"python3", "-c", agentToolsScript, "/input/event.json", "/work/output/result.json"}},
		"prompt_template": "Make the tool calls in /input/event.json.", "timeout_sec": agentToolsTimeoutSec, "capability_policy": policy,
	}
	return j.launch(t, spec, map[string]any{"inputs": map[string]any{"calls": calls}, "input_untrusted": untrusted, "tenant": j.tenant})
}

// launch stores spec as a new version of the agent, creating the agent
// first, and starts a run of it with request.
func (j *agentToolsJourney) launch(t *testing.T, spec, request map[string]any) string {
	t.Helper()
	path, versionField := "/v1/agents/"+j.name+"/versions", "version"
	if !j.created {
		spec["name"], path, versionField = j.name, "/v1/agents", "latest_version"
	}
	r := j.tg.apiCall(http.MethodPost, path, spec, j.key)
	if r.err != nil || r.status != http.StatusCreated {
		t.Fatalf("POST %s: %s", path, r)
	}
	j.created = true
	version := int(num(jsonBody(t, r), versionField))
	request["version"] = version
	r = j.tg.apiCall(http.MethodPost, "/v1/agents/"+j.name+"/runs", request, j.key)
	if r.err != nil || r.status != http.StatusAccepted {
		t.Fatalf("start a run of version %d: %s", version, r)
	}
	id := str(jsonBody(t, r), "id")
	if id == "" {
		t.Fatalf("the run has no id: %s", r)
	}
	return id
}

// run reads the run.
func (j *agentToolsJourney) run(t *testing.T, id string) map[string]any {
	t.Helper()
	return jsonBody(t, j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+id, nil, j.key))
}

// ended waits for the run to reach state want; any other end fails.
func (j *agentToolsJourney) ended(t *testing.T, id, want string) {
	t.Helper()
	var run map[string]any
	eventually(t, "the run's end", agentToolsRunWait, 3*time.Second, func() (bool, string) {
		run = j.run(t, id)
		return str(run, "finished_at") != "", compact(run)
	})
	if str(run, "state") != want {
		out := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+id+"/outputs", nil, j.key)
		t.Fatalf("run ended %s, want %s: %s; outputs: %s", str(run, "state"), want, compact(run), tail(string(out.body), 1500))
	}
}

// result waits for the run to succeed and returns what the script wrote,
// with one answer per call.
func (j *agentToolsJourney) result(t *testing.T, id string, calls int) agentToolsResult {
	t.Helper()
	j.ended(t, id, "succeeded")
	var out struct {
		Result agentToolsResult `json:"result"`
	}
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+id+"/outputs", nil, j.key)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &out) != nil || len(out.Result.Calls) != calls {
		t.Fatalf("run outputs, want %d calls: %s: %s", calls, r, tail(string(r.body), 1500))
	}
	return out.Result
}

// wantPage fails unless call i read the probe page.
func (r agentToolsResult) wantPage(t *testing.T, i int) {
	t.Helper()
	if c := r.Calls[i]; c.Error || !strings.Contains(c.Text, "gregale-e2e-probe") {
		t.Fatalf("call %d did not read the probe page (error=%t): %s", i+1, c.Error, tail(c.Text, 600))
	}
}

// wantRefused fails unless call i was refused with a message containing why.
func (r agentToolsResult) wantRefused(t *testing.T, i int, why string) {
	t.Helper()
	if c := r.Calls[i]; !c.Error || !strings.Contains(c.Text, why) {
		t.Fatalf("call %d: error=%t %q, want a refusal containing %q", i+1, c.Error, tail(c.Text, 600), why)
	}
}

func (j *agentToolsJourney) approvals(t *testing.T, run string) []any {
	t.Helper()
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/approvals", nil, j.key)
	if r.err != nil || r.status != http.StatusOK {
		t.Fatalf("list the run's approvals: %s", r)
	}
	return asList(jsonBody(t, r)["items"])
}

// pending waits until the run's nth approval, and no later one, waits for a
// decision, and checks it describes the held call: the tool, why it waits and
// the page it asked for.
func (j *agentToolsJourney) pending(t *testing.T, run string, nth int, reason, page string) string {
	t.Helper()
	return j.pendingCall(t, run, nth, browseTool, reason, page)
}

// pendingCall is pending for any tool; detail is part of its arguments.
func (j *agentToolsJourney) pendingCall(t *testing.T, run string, nth int, tool, reason, detail string) string {
	t.Helper()
	var items []any
	eventually(t, "a call waiting for approval", agentToolsRunWait, 2*time.Second, func() (bool, string) {
		if items = j.approvals(t, run); len(items) >= nth {
			return true, ""
		}
		state := j.run(t, run)
		if str(state, "finished_at") != "" {
			t.Fatalf("the run ended before call %d asked for approval: %s", nth, compact(state))
		}
		return false, compact(state)
	})
	got := items[len(items)-1]
	if len(items) != nth || str(got, "state") != "pending" || str(got, "tool") != tool || str(got, "reason") != reason ||
		!strings.Contains(str(got, "arguments_summary"), detail) {
		t.Fatalf("approvals = %s, want number %d pending for %s of %s with reason %s", compact(items), nth, tool, detail, reason)
	}
	return str(got, "id")
}

func (j *agentToolsJourney) decide(run, approval, decision string) httpResult {
	return j.tg.apiCall(http.MethodPost, "/v1/agent-runs/"+run+"/approvals/"+approval,
		map[string]any{"decision": decision, "note": "journey"}, j.key)
}

func (j *agentToolsJourney) mustDecide(t *testing.T, run, approval, decision, want string) {
	t.Helper()
	if r := j.decide(run, approval, decision); r.status != http.StatusOK || str(jsonBody(t, r), "state") != want {
		t.Fatalf("%s the call: %s, want state %s", decision, r, want)
	}
}

func agentToolMode(tool, mode string) map[string]any {
	return map[string]any{"name": tool, "mode": mode}
}

// allowWithinBudget: an allowed tool is listed and reads the page without
// asking; the call past the version's budget is refused.
func (j *agentToolsJourney) allowWithinBudget(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "allow")}, "budgets": map[string]any{"tool_calls": 1}},
		false, j.call("one"), j.call("two"))
	got := j.result(t, run, 2)
	if !slices.Contains(got.Tools, browseTool) && strings.Contains(got.Calls[0].Text, "switched off") {
		j.off = true
		t.Skip(got.Calls[0].Text)
	}
	if !slices.Equal(got.Tools, []string{browseTool}) {
		t.Fatalf("the run was offered %v, want only %s", got.Tools, browseTool)
	}
	got.wantPage(t, 0)
	got.wantRefused(t, 1, "has used its 1 tool calls")
	if items := j.approvals(t, run); len(items) != 0 {
		t.Fatalf("an allowed call asked for approval: %s", compact(items))
	}
}

// deniedToolRefused: a denied tool is not offered, and calling it anyway is
// refused. The other tool is there because a run without any gets no gateway.
func (j *agentToolsJourney) deniedToolRefused(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "deny"), agentToolMode("web_fetch", "allow")}},
		false, j.call("one"))
	got := j.result(t, run, 1)
	if slices.Contains(got.Tools, browseTool) {
		t.Fatalf("the run was offered the denied tool: %v", got.Tools)
	}
	got.wantRefused(t, 0, "not allowed by this agent version's capability policy")
}

// approveThenDeny: in approve mode every call waits. The approved one runs,
// the denied one tells the agent so, and a decision is final.
func (j *agentToolsJourney) approveThenDeny(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "approve")}}, false, j.call("one"), j.call("two"))
	first := j.pending(t, run, 1, "policy", j.page+"one")
	j.mustDecide(t, run, first, "approve", "approved")
	second := j.pending(t, run, 2, "policy", j.page+"two")
	j.mustDecide(t, run, second, "deny", "denied")
	if r := j.decide(run, second, "approve"); r.status != http.StatusConflict || problemCode(r.body) != "agent_run_approval_closed" {
		t.Fatalf("approving a denied call: %s, want 409 agent_run_approval_closed", r)
	}
	got := j.result(t, run, 2)
	got.wantPage(t, 0)
	got.wantRefused(t, 1, "the seller denied this "+browseTool+" call")
}

// taintHoldsNextCall: the first page needs no approval. Having read it, the
// run is tainted, so its next call to the sensitive tool waits although the
// policy allows the tool, and runs once approved.
func (j *agentToolsJourney) taintHoldsNextCall(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "allow")}, "sensitive": []string{browseTool}},
		false, j.call("one"), j.call("two"))
	held := j.pending(t, run, 1, "taint", j.page+"two")
	j.mustDecide(t, run, held, "approve", "approved")
	got := j.result(t, run, 2)
	got.wantPage(t, 0)
	got.wantPage(t, 1)
}

// taintModeDenyRefuses: a run started on untrusted input is tainted from the
// start, and under taint_mode deny nobody is asked.
func (j *agentToolsJourney) taintModeDenyRefuses(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "allow")}, "sensitive": []string{browseTool},
		"taint_mode": "deny"}, true, j.call("one"))
	j.result(t, run, 1).wantRefused(t, 0, "this run has read outside content (input)")
	if items := j.approvals(t, run); len(items) != 0 {
		t.Fatalf("taint_mode deny asked for approval: %s", compact(items))
	}
}

// cancelClosesApproval: cancelling a run whose call waits ends the run and
// the wait; the call can no longer be approved.
func (j *agentToolsJourney) cancelClosesApproval(t *testing.T) {
	run := j.start(t, map[string]any{"tools": []any{agentToolMode(browseTool, "approve")}}, false, j.call("one"))
	held := j.pending(t, run, 1, "policy", j.page+"one")
	if r := j.tg.apiCall(http.MethodDelete, "/v1/agent-runs/"+run, nil, j.key); r.status/100 != 2 {
		t.Fatalf("cancel the run: %s", r)
	}
	if r := j.decide(run, held, "approve"); r.status != http.StatusConflict || problemCode(r.body) != "agent_run_approval_closed" {
		t.Fatalf("approving a cancelled run's call: %s, want 409 agent_run_approval_closed", r)
	}
	j.ended(t, run, "cancelled")
	if items := j.approvals(t, run); len(items) != 1 || str(items[0], "state") != "closed" {
		t.Fatalf("approvals after the cancel = %s, want the one closed", compact(items))
	}
}
