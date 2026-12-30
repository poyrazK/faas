package journeys

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// Private calls of hosted agents (ADR-20261230130000) against a deployed
// Gregale. The runs make scripted calls with plain HTTP, so no model is used.

// agentPrivateScript is the run's harness: `python3 -c SCRIPT EVENT RESULT`.
// EVENT holds {"calls": [{"method", "url"}]}.
const agentPrivateScript = `
import json, sys, urllib.error, urllib.request
calls = json.load(open(sys.argv[1]))["calls"]
result = {"tools": [], "calls": []}
for call in calls:
    data = b"{}" if call["method"] != "GET" else None
    req = urllib.request.Request(call["url"], data, method=call["method"])
    try:
        with urllib.request.urlopen(req, timeout=90) as resp:
            code, text = resp.status, resp.read().decode(errors="replace")
    except urllib.error.HTTPError as e:
        code, text = e.code, e.read().decode(errors="replace")
    except OSError as e:
        code, text = 0, str(e)
    result["calls"].append({"error": code != 200, "text": "%d %s" % (code, text[:2000])})
    print(call["method"], call["url"], code, flush=True)
with open(sys.argv[2], "w") as f:
    json.dump(result, f)
`

type agentPrivateJourney struct {
	agentToolsJourney
	app string
}

// TestAgentPrivateAccess is a customer whose agent uses their internal app.
func TestAgentPrivateAccess(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentPrivateJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("private")}}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	j.app = tg.app(t, "agent-private")
	j.skipOff(t)
	tg.deployVersion(t, j.app, "v1")
	s := newStory(t)
	s.step("app_decides_first", j.appDecides)
	s.step("run_reads_and_changes", j.readsAndChanges)
	s.check("read_only_refuses_a_change", j.readOnly)
	s.check("outside_content_leaves_reads", j.outsideContent)
	s.check("app_takes_it_back", j.takenBack)
}

func (j *agentPrivateJourney) policy(app map[string]any) map[string]any {
	app["app"] = j.app
	return map[string]any{"private": map[string]any{"apps": []any{app}}}
}

func (j *agentPrivateJourney) skipOff(t *testing.T) {
	t.Helper()
	probe := map[string]any{"name": j.name + "-off", "harness": map[string]any{"preset": "codex"}, "prompt_template": "x", "capability_policy": j.policy(map[string]any{})}
	r := j.tg.apiCall(http.MethodPost, "/v1/agents", probe, j.key)
	switch {
	case r.status == http.StatusCreated:
		j.tg.apiCall(http.MethodDelete, "/v1/agents/"+j.name+"-off", nil, j.key)
	case strings.Contains(string(r.body), "not available yet"), strings.Contains(string(r.body), `unknown field \"private\"`):
		t.Skip(tail(string(r.body), 300))
	default:
		t.Fatalf("create an agent with the policy: %s", r)
	}
}

// calls runs the methods against the app and returns what each answered.
func (j *agentPrivateJourney) calls(t *testing.T, app map[string]any, untrusted bool, methods ...string) agentToolsResult {
	t.Helper()
	var calls []map[string]any
	for _, m := range methods {
		calls = append(calls, map[string]any{"method": m, "url": "http://" + j.app + ".internal/"})
	}
	spec := map[string]any{
		"harness": map[string]any{"preset": "codex",
			"run": []string{"python3", "-c", agentPrivateScript, "/input/event.json", "/work/output/result.json"}},
		"prompt_template": "Make the calls in /input/event.json.", "timeout_sec": agentToolsTimeoutSec, "capability_policy": j.policy(app),
	}
	run := j.launch(t, spec, map[string]any{"inputs": map[string]any{"calls": calls}, "input_untrusted": untrusted, "tenant": ""})
	return j.result(t, run, len(methods))
}

func (r agentToolsResult) wantAnswer(t *testing.T, i int, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(r.Calls[i].Text, part) {
			t.Fatalf("call %d answered %q, want %q", i+1, tail(r.Calls[i].Text, 600), part)
		}
	}
}

func (j *agentPrivateJourney) appDecides(t *testing.T) {
	j.calls(t, map[string]any{"trusted": true}, false, "GET").wantAnswer(t, 0, "403 ", "agent_private_denied", "agent_caller_environments")
	j.tg.ok(t, time.Minute, "app", j.app, "--agent-callers", "production")
}

func (j *agentPrivateJourney) readsAndChanges(t *testing.T) {
	r := j.calls(t, map[string]any{"trusted": true}, false, "GET", "POST")
	r.wantAnswer(t, 0, "200 ", "v1")
	r.wantAnswer(t, 1, "200 ")
}

func (j *agentPrivateJourney) readOnly(t *testing.T) {
	r := j.calls(t, map[string]any{"trusted": true, "read_only": true}, false, "POST", "GET")
	r.wantAnswer(t, 0, "403 ", "read-only")
	r.wantAnswer(t, 1, "200 ")
}

// outsideContent: an app not marked trusted is outside content itself, and an
// untrusted input is from the start.
func (j *agentPrivateJourney) outsideContent(t *testing.T) {
	r := j.calls(t, map[string]any{}, false, "GET", "POST", "GET")
	r.wantAnswer(t, 0, "200 ")
	r.wantAnswer(t, 1, "403 ", "outside content")
	r.wantAnswer(t, 2, "200 ")
	j.calls(t, map[string]any{"trusted": true}, true, "POST").wantAnswer(t, 0, "403 ", "outside content")
}

func (j *agentPrivateJourney) takenBack(t *testing.T) {
	j.tg.ok(t, time.Minute, "app", j.app, "--agent-callers", "none")
	j.calls(t, map[string]any{"trusted": true}, false, "GET").wantAnswer(t, 0, "403 ", "agent_caller_environments")
}
