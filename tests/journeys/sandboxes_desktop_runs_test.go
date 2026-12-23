package journeys

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// The scripted models of the probe's Anthropic stand-in
// (testdata/probe-node/desktop-model.js).
const (
	desktopRunModel       = "claude-e2e-desktop"
	desktopRunAnswerModel = "claude-e2e-answer"
	desktopRunSlowModel   = "claude-e2e-slow"
	// desktopRunFile is where the scripted model's typed commands write.
	desktopRunFile = "/tmp/e2e-desktop-run"
	desktopRunWait = 5 * time.Minute
)

// TestSandboxDesktopRuns gives a desktop session goals (`gregale sandbox
// desktop run`, ADR-20261215080439) that a scripted model works through: an
// Anthropic integration whose provider is the shared probe, so the journey
// needs no provider key and spends nothing.
//
//   - a run looks, types and answers; the model got the screens it asked for
//   - its trace has the screenshots, a turn's clicks and typing ran as one
//     action (amendment 1), and nothing after a failed call ran
//   - a schema answer that does not match is asked for once more
//   - a second run on the session is refused while one is active, and a
//     cancelled run stays cancelled and calls the model no more
//   - a run past --max-steps fails with its code, as does another account's
//     integration
//
// With GREGALE_E2E_DESKTOP_RUN_INTEGRATION, an Anthropic or OpenAI
// integration of the account with a real key, real_model also has
// GREGALE_E2E_DESKTOP_RUN_MODEL (default claude-sonnet-5-5) read a value off
// the screen; that call is billed by the provider.
func TestSandboxDesktopRuns(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &desktopRunsJourney{sandboxJourney: sandboxJourney{tg: tg, label: tg.slug("sbxrun"), top: t},
		marker: "e2e-marker-" + randomHex(t, 12)}
	s := newStory(t)
	if !s.step("open_desktop", j.openDesktop) {
		return
	}
	if j.token == "" {
		t.Skip("desktop runs are not offered here")
	}
	if !s.step("connect_model", j.connectModel) {
		return
	}
	s.step("run_answers", j.runAnswers)
	s.check("trace_and_grouping", j.traceAndGrouping)
	s.check("schema_answer_retried", j.schemaAnswer)
	s.check("one_active_run_and_cancel", j.activeAndCancel)
	s.check("step_limit", j.stepLimit)
	s.check("unknown_integration_refused", j.unknownIntegration)
	s.check("list", j.list)
	s.check("real_model", j.realModel)
}

type desktopRunsJourney struct {
	sandboxJourney
	marker      string
	integration string
	// run is the scripted run; runs are all this journey started, in order.
	run  string
	runs []string
}

// desktopRunView is a run as `gregale sandbox desktop runs get` prints it.
type desktopRunView struct {
	ID         string          `json:"id"`
	State      string          `json:"state"`
	Steps      int             `json:"steps"`
	Answer     string          `json:"answer"`
	Data       json.RawMessage `json:"data"`
	FinishedAt string          `json:"finished_at"`
	Error      struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
	} `json:"error"`
	Usage struct {
		Calls        int   `json:"calls"`
		InputTokens  int64 `json:"input_tokens"`
		OutputTokens int64 `json:"output_tokens"`
	} `json:"usage"`
	Trace []struct {
		Note        string `json:"note"`
		AIRequestID string `json:"ai_request_id"`
		Actions     []struct {
			Member        string `json:"member"`
			Seq           int    `json:"seq"`
			ScreenshotURL string `json:"screenshot_url"`
			Error         string `json:"error"`
		} `json:"actions"`
	} `json:"trace"`
}

func desktopRunFrom(t *testing.T, res cliResult) desktopRunView {
	t.Helper()
	var v desktopRunView
	if err := json.Unmarshal(res.stdout, &v); err != nil || v.ID == "" {
		t.Fatalf("gregale %s printed no run (exit %d, %v): %s\n%s", strings.Join(res.args, " "), res.exit, err,
			tail(string(res.stdout), 1000), res.problem())
	}
	return v
}

// openDesktop starts a desktop session with a terminal open for the model
// to type in. It leaves token empty where runs or desktops are not offered.
func (j *desktopRunsJourney) openDesktop(t *testing.T) {
	j.key, _ = j.tg.scopedKeyWithID(t, j.top, "sbx-run", "deploy:write", "sandboxes:write")
	res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{"preset": "desktop", "resolution": "1024x768",
		"network": map[string]any{"mode": "none"}, "labels": map[string]string{"e2ej": j.label}}, j.key)
	if res.err != nil {
		t.Fatalf("create desktop: %v", res.err)
	}
	if code := problemCode(res.body); code == "sandbox_unsupported" ||
		code == "agent_limit" && strings.Contains(string(res.body), "SandboxDesktopEnabled") {
		t.Skipf("no sandbox desktops here: %s", tail(string(res.body), 300))
	}
	var v sandboxView
	if res.status/100 != 2 || json.Unmarshal(res.body, &v) != nil || v.ID == "" {
		j.skipUnavailable(t, res)
		t.Fatalf("create desktop: %s", j.tg.redact(res.String()))
	}
	j.id = v.ID
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+v.ID, nil, j.key) })
	runs := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id+"/runs", nil, j.key)
	switch code := problemCode(runs.body); {
	case runs.status == http.StatusNotFound && code == "", code == "capability_not_released", code == "sandbox_desktop_run_unavailable":
		t.Skipf("desktop runs are not offered here: %s", tail(string(runs.body), 300))
	case runs.err != nil || runs.status != http.StatusOK:
		t.Fatalf("list the new desktop's runs: %s", j.tg.redact(runs.String()))
	}
	token := j.waitReady(t, j.id)
	j.token = token
	j.desktopCmd(t, "launch", "xfce4-terminal")
}

// desktopCmd runs gregale-desktop inside the session.
func (j *desktopRunsJourney) desktopCmd(t *testing.T, args ...string) {
	t.Helper()
	res := j.data(http.MethodPost, j.id, j.token, "/exec", nil, map[string]any{
		"cmd": append([]string{"/usr/local/bin/gregale-desktop"}, args...), "env": map[string]string{"DISPLAY": ":0"}, "timeout_ms": 60000})
	var out sandboxExec
	if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &out) != nil || out.ExitCode != 0 {
		t.Fatalf("gregale-desktop %s: %s", strings.Join(args, " "), j.tg.redact(res.String()))
	}
}

// connectModel makes the Anthropic integration on the shared probe with a
// made-up key.
func (j *desktopRunsJourney) connectModel(t *testing.T) {
	_, provider := j.tg.sharedProbe(t)
	owner, _ := j.tg.scopedKeyWithID(t, j.top, "sbx-run-ai")
	created := j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name": j.tg.slug("sbx-run"), "origin": provider, "allowed_methods": []string{"POST"},
		"allowed_path_prefixes": []string{"/v1/messages"}, "ai_provider": "anthropic"}, owner)
	if created.err != nil || created.status/100 != 2 {
		t.Fatalf("create the AI integration: %s", created)
	}
	j.integration = str(jsonBody(t, created), "id")
	if j.integration == "" {
		t.Fatalf("the created integration has no id: %s", created)
	}
	id := j.integration
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/outbound/integrations/"+id, nil, owner) })
	key := "sk-ant-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	if res := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/credential",
		map[string]any{"authorization": "Bearer " + key}, owner); res.err != nil || res.status/100 != 2 {
		t.Fatalf("store the provider key: %s", j.tg.redact(res.String()))
	}
}

// start runs `gregale sandbox desktop run` on the session.
func (j *desktopRunsJourney) start(t *testing.T, model string, extra ...string) cliResult {
	t.Helper()
	args := append([]string{"sandbox", "desktop", "run", j.id, "--goal", "Play the script for " + j.marker + ".",
		"--integration", j.integration, "--model", model}, extra...)
	return j.tg.run(t, desktopRunWait, args...)
}

// get reads a run and its trace; a failed run's exit is 1 with the run
// printed all the same.
func (j *desktopRunsJourney) get(t *testing.T, id string) desktopRunView {
	t.Helper()
	return desktopRunFrom(t, j.tg.run(t, time.Minute, "sandbox", "desktop", "runs", "get", j.id, id))
}

// typed is what the model's commands wrote.
func (j *desktopRunsJourney) typed(t *testing.T) string {
	t.Helper()
	return j.mustRunIn(t, j.id, j.token, "cat "+desktopRunFile)
}

func (j *desktopRunsJourney) runAnswers(t *testing.T) {
	res := j.start(t, desktopRunModel)
	run := desktopRunFrom(t, res)
	j.run, j.runs = run.ID, append(j.runs, run.ID)
	if res.exit != 0 || run.State != "succeeded" {
		t.Fatalf("the run ended %s (exit %d): %s %s", run.State, res.exit, run.Error.Code, run.Error.Detail)
	}
	t.Logf("metric desktop_run_scripted_s=%.1f", res.elapsed.Seconds())
	// Three screenshots asked for; the click off the screen failed and the
	// typing after it did not run.
	if want := j.marker + " screens=3 errors=2 not_executed=1"; run.Answer != want {
		t.Errorf("the model answered %q, want %q", run.Answer, want)
	}
	if run.Steps != 4 || run.Usage.Calls != 5 || run.Usage.InputTokens != 5*12 || run.Usage.OutputTokens != 5*30 {
		t.Errorf("%d steps and usage %+v, want 4 steps and 5 calls of 12 and 30 tokens", run.Steps, run.Usage)
	}
	if got, want := j.typed(t), j.marker+"\ntwo\nthree\n"; strings.TrimSpace(got) != strings.TrimSpace(want) {
		t.Errorf("the typed commands wrote %q, want %q", got, want)
	}
}

func (j *desktopRunsJourney) traceAndGrouping(t *testing.T) {
	run := j.get(t, j.run)
	var members []string
	for _, st := range run.Trace {
		var step []string
		for _, a := range st.Actions {
			step = append(step, a.Member)
		}
		members = append(members, strings.Join(step, " "))
		if st.AIRequestID == "" || !strings.HasPrefix(st.Note, "Scripted turn ") {
			t.Errorf("a step has AI request %q and note %q", st.AIRequestID, st.Note)
		}
	}
	want := []string{"screenshot", "mouse_move type key type key screenshot", "type wait key screenshot", "left_click type"}
	if !slices.Equal(members, want) {
		t.Fatalf("trace %q, want %q", members, want)
	}
	chain, waited, failed := run.Trace[1].Actions, run.Trace[2].Actions, run.Trace[3].Actions
	for _, a := range chain {
		if a.Error != "" || a.Seq == 0 || a.Seq != chain[0].Seq {
			t.Errorf("%s ran as action %d (error %q), want the turn's one action %d", a.Member, a.Seq, a.Error, chain[0].Seq)
		}
	}
	// A wait joins the group once faas_sandbox_desktop_run_wait_steps is on
	// (amendment 5); before, it runs no action and splits the turn.
	t.Logf("metric desktop_run_wait_grouped=%d", map[bool]int{true: 1}[waited[1].Seq != 0 && waited[1].Seq == waited[2].Seq])
	if failed[0].Error == "" || failed[0].Seq != 0 || !strings.HasPrefix(failed[1].Error, "Not executed") || failed[1].Seq != 0 {
		t.Errorf("the click off the screen and the typing after it: %+v", failed)
	}
	shot := chain[len(chain)-1].ScreenshotURL
	if shot == "" {
		t.Fatal("the turn's screenshot has no screenshot_url")
	}
	res := j.tg.apiCall(http.MethodGet, shot, nil, j.key)
	if res.err != nil || res.status != http.StatusOK || !bytes.HasPrefix(res.body, []byte{0xff, 0xd8, 0xff}) || len(res.body) < 4096 {
		t.Errorf("GET %s = %d, %d bytes (%v), want a JPEG", shot, res.status, len(res.body), res.err)
	}
}

func (j *desktopRunsJourney) schemaAnswer(t *testing.T) {
	res := j.start(t, desktopRunAnswerModel, "--schema",
		`{"type":"object","properties":{"marker":{"type":"string"},"ok":{"type":"boolean"}},"required":["marker","ok"],"additionalProperties":false}`)
	run := desktopRunFrom(t, res)
	j.runs = append(j.runs, run.ID)
	var data struct {
		Marker string `json:"marker"`
		OK     bool   `json:"ok"`
	}
	if res.exit != 0 || run.State != "succeeded" || json.Unmarshal(run.Data, &data) != nil || data.Marker != j.marker || !data.OK {
		t.Errorf("schema run: %s, data %s, error %+v", run.State, run.Data, run.Error)
	}
	if run.Usage.Calls != 2 || run.Steps != 0 {
		t.Errorf("%d model calls and %d steps, want the answer asked for twice", run.Usage.Calls, run.Steps)
	}
}

func (j *desktopRunsJourney) activeAndCancel(t *testing.T) {
	started := j.start(t, desktopRunSlowModel, "--no-wait")
	if started.exit != 0 {
		t.Fatalf("start: %s", started.problem())
	}
	run := desktopRunFrom(t, started)
	j.runs = append(j.runs, run.ID)
	defer j.tg.run(t, time.Minute, "sandbox", "desktop", "runs", "cancel", j.id, run.ID)
	eventually(t, "the run's first turn", 2*time.Minute, time.Second, func() (bool, string) {
		v := j.get(t, run.ID)
		return v.Steps > 0, v.State
	})
	second := j.start(t, desktopRunSlowModel, "--no-wait")
	if second.exit == 0 || second.problemCode() != "sandbox_desktop_run_active" || !strings.Contains(second.problem(), run.ID) {
		t.Errorf("a second run on the session: exit %d %s, want sandbox_desktop_run_active naming %s", second.exit, second.problem(), run.ID)
	}
	cancelled := desktopRunFrom(t, j.tg.ok(t, time.Minute, "sandbox", "desktop", "runs", "cancel", j.id, run.ID))
	if cancelled.State != "cancelled" || cancelled.FinishedAt == "" {
		t.Fatalf("after the cancel the run is %s (finished_at %q)", cancelled.State, cancelled.FinishedAt)
	}
	// Longer than a turn of the script, so a run still going would show.
	time.Sleep(8 * time.Second)
	if later := j.get(t, run.ID); later.State != "cancelled" || later.Steps != cancelled.Steps || later.Usage.Calls != cancelled.Usage.Calls {
		t.Errorf("the cancelled run went on: %s, %d steps and %d calls; it had %d and %d", later.State, later.Steps, later.Usage.Calls,
			cancelled.Steps, cancelled.Usage.Calls)
	}
}

func (j *desktopRunsJourney) stepLimit(t *testing.T) {
	res := j.start(t, desktopRunSlowModel, "--max-steps", "1")
	run := desktopRunFrom(t, res)
	j.runs = append(j.runs, run.ID)
	if res.exit != 1 || run.State != "failed" || run.Error.Code != "sandbox_desktop_run_step_limit" || run.Steps != 1 {
		t.Errorf("a run of one step: exit %d, %s after %d steps, error %+v", res.exit, run.State, run.Steps, run.Error)
	}
}

func (j *desktopRunsJourney) unknownIntegration(t *testing.T) {
	res := j.tg.run(t, time.Minute, "sandbox", "desktop", "run", j.id, "--goal", "x", "--model", desktopRunModel,
		"--integration", "00000000-0000-4000-8000-000000000001", "--no-wait")
	if res.exit == 0 || res.problemCode() != "sandbox_desktop_run_integration_unsupported" {
		t.Errorf("an integration of no account: exit %d %s", res.exit, res.problem())
	}
}

// list has every run the journey started, newest first.
func (j *desktopRunsJourney) list(t *testing.T) {
	var got []string
	for _, r := range objects(t, j.tg.ok(t, time.Minute, "sandbox", "desktop", "runs", "list", j.id).stdout) {
		got = append(got, str(r, "id"))
	}
	want := slices.Clone(j.runs)
	slices.Reverse(want)
	if !slices.Equal(got, want) {
		t.Errorf("runs list %v, want %v", got, want)
	}
}

// realModel has a real model read a value off the terminal.
func (j *desktopRunsJourney) realModel(t *testing.T) {
	integration := os.Getenv("GREGALE_E2E_DESKTOP_RUN_INTEGRATION")
	if integration == "" {
		t.Skip("set GREGALE_E2E_DESKTOP_RUN_INTEGRATION to an Anthropic or OpenAI integration with a real key")
	}
	model := os.Getenv("GREGALE_E2E_DESKTOP_RUN_MODEL")
	if model == "" {
		model = "claude-sonnet-5-5"
	}
	value := randomHex(t, 8)
	j.mustRunIn(t, j.id, j.token, "echo "+value+" > /tmp/e2e-desktop-value")
	res := j.tg.run(t, desktopRunWait, "sandbox", "desktop", "run", j.id, "--integration", integration, "--model", model,
		"--max-steps", "12", "--goal", "In the open terminal window run: clear; cat /tmp/e2e-desktop-value . Then answer with the 8 characters it printed.")
	run := desktopRunFrom(t, res)
	if run.State != "succeeded" || !strings.Contains(run.Answer, value) {
		t.Fatalf("%s: %s after %d steps, answer %q, want %s; error %+v", model, run.State, run.Steps, run.Answer, value, run.Error)
	}
	t.Logf("metric desktop_run_real_s=%.1f", res.elapsed.Seconds())
}
