package journeys

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// The scripted models of the probe's Anthropic stand-in
// (testdata/probe-node/desktop-model.js), and its OpenAI one.
const (
	desktopRunModel       = "claude-e2e-desktop"
	desktopRunAnswerModel = "claude-e2e-answer"
	desktopRunSlowModel   = "claude-e2e-slow"
	desktopRunHelpModel   = "claude-e2e-help"
	desktopRunFilesModel  = "claude-e2e-files"
	desktopRunInputModel  = "claude-e2e-input"
	desktopRunOpenAIModel = "gpt-e2e-desktop"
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
//   - a run that asks for a person waits; the test takes the live view over
//     VNC, types and leaves, and the run goes on (amendment 27's email or
//     notification goes to the account's holder)
//   - an OpenAI integration works through the Responses API's computer tool
//     (amendment 3)
//   - a run without a session opens a desktop of its own, which closes when
//     the run ends (amendment 7)
//   - a file such a run saves outlives its desktop: --output-dir and
//     'runs download' save it (amendment 8)
//   - --file puts local files on such a desktop, a batch runs once for each
//     input and a schedule is saved and removed (amendments 9 and 10)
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
	s.check("help_and_hand_back", j.helpAndHandBack)
	s.check("openai_run", j.openAIRun)
	s.check("list", j.list)
	s.check("one_call_run", j.oneCallRun)
	s.check("one_call_run_files", j.oneCallRunFiles)
	s.check("batch_with_files", j.batchWithFiles)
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
	ID    string `json:"id"`
	State string `json:"state"`
	Help  *struct {
		Reason string `json:"reason"`
		Watch  string `json:"watch"`
	} `json:"help"`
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
		CacheRead    int64 `json:"cache_read_tokens"`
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

// connectModel makes the Anthropic integration; connect makes one on the
// shared probe with a made-up key.
func (j *desktopRunsJourney) connectModel(t *testing.T) {
	j.integration = j.connect(t, "anthropic", "/v1/messages", "sk-ant-e2e-")
}

func (j *desktopRunsJourney) connect(t *testing.T, aiProvider, path, keyPrefix string) string {
	t.Helper()
	_, provider := j.tg.sharedProbe(t)
	owner, _ := j.tg.scopedKeyWithID(t, j.top, "sbx-run-"+aiProvider)
	created := j.tg.apiCall(http.MethodPost, "/v1/outbound/integrations", map[string]any{
		"name": j.tg.slug("sbx-run-" + aiProvider), "origin": provider, "allowed_methods": []string{"POST"},
		"allowed_path_prefixes": []string{path}, "ai_provider": aiProvider}, owner)
	if created.err != nil || created.status/100 != 2 {
		t.Fatalf("create the AI integration: %s", created)
	}
	id := str(jsonBody(t, created), "id")
	if id == "" {
		t.Fatalf("the created integration has no id: %s", created)
	}
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/outbound/integrations/"+id, nil, owner) })
	key := keyPrefix + randomHex(t, 24)
	j.tg.addSensitive(key)
	if res := j.tg.apiCall(http.MethodPut, "/v1/outbound/integrations/"+id+"/credential",
		map[string]any{"authorization": "Bearer " + key}, owner); res.err != nil || res.status/100 != 2 {
		t.Fatalf("store the provider key: %s", j.tg.redact(res.String()))
	}
	return id
}

// start runs `gregale sandbox desktop run` on the session.
func (j *desktopRunsJourney) start(t *testing.T, model string, extra ...string) cliResult {
	t.Helper()
	args := append([]string{"sandbox", "desktop", "run", j.id, "--goal", "Play the script for " + j.marker + ".",
		"--integration", j.integration, "--model", model}, extra...)
	return j.tg.run(t, desktopRunWait, args...)
}

// startAndLeave starts a run without waiting and cancels it at the step's
// end, should it still go.
func (j *desktopRunsJourney) startAndLeave(t *testing.T, model string) desktopRunView {
	t.Helper()
	res := j.start(t, model, "--no-wait")
	if res.exit != 0 {
		t.Fatalf("start: %s", res.problem())
	}
	run := desktopRunFrom(t, res)
	j.runs = append(j.runs, run.ID)
	t.Cleanup(func() { j.tg.run(t, time.Minute, "sandbox", "desktop", "runs", "cancel", j.id, run.ID) })
	return run
}

// get reads a run and its trace; a failed run's exit is 1 with the run
// printed all the same.
func (j *desktopRunsJourney) get(t *testing.T, id string) desktopRunView {
	t.Helper()
	return desktopRunFrom(t, j.tg.run(t, time.Minute, "sandbox", "desktop", "runs", "get", j.id, id))
}

// sh runs a shell command in the session with a fresh token: a token lasts
// 15 minutes, which the probe's build and the runs together can pass.
func (j *desktopRunsJourney) sh(t *testing.T, script string) string {
	t.Helper()
	return j.mustRunIn(t, j.id, j.view(t, j.id).Token, script)
}

// typed is what the model's commands wrote.
func (j *desktopRunsJourney) typed(t *testing.T) string {
	t.Helper()
	return j.sh(t, "cat "+desktopRunFile)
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
	// A wait between the turn's actions is a step of the same action
	// (amendment 5, faas_sandbox_desktop_run_wait_steps).
	for _, a := range waited {
		if a.Error != "" || a.Seq == 0 || a.Seq != waited[0].Seq {
			t.Errorf("%s in the turn with a wait ran as action %d (error %q), want the turn's one action %d", a.Member, a.Seq, a.Error, waited[0].Seq)
		}
	}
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
	run := j.startAndLeave(t, desktopRunSlowModel)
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

// helpAndHandBack is the person a run asks for: it connects to the
// interactive live view, types in the terminal and leaves.
func (j *desktopRunsJourney) helpAndHandBack(t *testing.T) {
	const file = "/tmp/e2e-desktop-help"
	run := j.startAndLeave(t, desktopRunHelpModel)
	var waiting desktopRunView
	eventually(t, "the run waiting for a person", 2*time.Minute, time.Second, func() (bool, string) {
		waiting = j.get(t, run.ID)
		if waiting.FinishedAt != "" {
			t.Fatalf("the run ended %s before it asked: %+v", waiting.State, waiting.Error)
		}
		return waiting.State == "waiting_for_person", waiting.State
	})
	if waiting.Help == nil || waiting.Help.Reason != "captcha" || !strings.Contains(waiting.Help.Watch, j.id) {
		t.Errorf("the waiting run's help is %+v, want a captcha and how to watch %s", waiting.Help, j.id)
	}
	person := j.takeOver(t)
	person.typeLine(t, "echo person >> "+file)
	eventually(t, "what the person typed", 30*time.Second, time.Second, func() (bool, string) {
		got := j.sh(t, "cat "+file+" 2>/dev/null || true")
		return strings.TrimSpace(got) == "person", got
	})
	// Longer than agentd's 15 s help poll: a person still there has not
	// handed back.
	time.Sleep(18 * time.Second)
	if v := j.get(t, run.ID); v.State != "waiting_for_person" {
		t.Fatalf("the run is %s while the person still has the desktop", v.State)
	}
	left := time.Now()
	person.leave()
	var done desktopRunView
	eventually(t, "the run going on after the hand-back", 2*time.Minute, time.Second, func() (bool, string) {
		done = j.get(t, run.ID)
		return done.FinishedAt != "", done.State
	})
	t.Logf("metric desktop_run_after_hand_back_s=%.1f", time.Since(left).Seconds())
	// The screens: the one it took before asking, the one the hand-back
	// brought and the last turn's.
	if want := j.marker + " handed_back=1 screens=3 errors=0"; done.State != "succeeded" || done.Answer != want {
		t.Errorf("the run ended %s with %q, want %q; error %+v", done.State, done.Answer, want, done.Error)
	}
	if done.Help != nil {
		t.Errorf("the finished run still shows help %+v", done.Help)
	}
	if got := j.sh(t, "cat "+file); strings.TrimSpace(got) != "person\nafter" {
		t.Errorf("the person and then the model wrote %q", got)
	}
}

// openAIRun is a run on an OpenAI integration: the stand-in checks that
// every call came back unchanged with its reasoning and its screen.
func (j *desktopRunsJourney) openAIRun(t *testing.T) {
	integration := j.connect(t, "openai", "/v1/responses", "sk-e2e-")
	res := j.tg.run(t, desktopRunWait, "sandbox", "desktop", "run", j.id, "--goal", "Play the script for "+j.marker+".",
		"--integration", integration, "--model", desktopRunOpenAIModel)
	run := desktopRunFrom(t, res)
	j.runs = append(j.runs, run.ID)
	if want := j.marker + " screens=3 errors=1 not_executed=1"; res.exit != 0 || run.State != "succeeded" || run.Answer != want {
		t.Fatalf("the run ended %s with %q, want %q; error %+v", run.State, run.Answer, want, run.Error)
	}
	// Cached input is counted apart.
	if u := run.Usage; run.Steps != 3 || u.Calls != 4 || u.InputTokens != 4*8 || u.CacheRead != 4*4 || u.OutputTokens != 4*30 {
		t.Errorf("%d steps and usage %+v, want 3 steps and 4 calls of 8 new, 4 cached and 30 output tokens", run.Steps, u)
	}
	if got := j.sh(t, "cat /tmp/e2e-desktop-openai"); strings.TrimSpace(got) != j.marker {
		t.Errorf("the typed command wrote %q, want %q", got, j.marker)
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

// oneCallRun starts a run with no session: the desktop it opens closes with
// it, and the run stays readable by the session it names.
func (j *desktopRunsJourney) oneCallRun(t *testing.T) {
	probe := j.tg.apiCall(http.MethodPost, "/v1/desktop-runs", map[string]any{}, j.key)
	if probe.err == nil && probe.status == http.StatusNotFound && problemCode(probe.body) == "" {
		t.Skip("this release has no one-call desktop runs")
	}
	res := j.tg.run(t, desktopRunWait, "sandbox", "desktop", "run", "--goal", "Play the script for "+j.marker+".",
		"--integration", j.integration, "--model", desktopRunAnswerModel, "--network", "none", "--label", "e2ej="+j.label)
	var run struct {
		ID        string `json:"id"`
		SandboxID string `json:"sandbox_id"`
		State     string `json:"state"`
		Answer    string `json:"answer"`
	}
	if err := json.Unmarshal(res.stdout, &run); err != nil || run.SandboxID == "" {
		t.Fatalf("the run printed no session (exit %d, %v): %s", res.exit, err, res.problem())
	}
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+run.SandboxID, nil, j.key) })
	if res.exit != 0 || run.State != "succeeded" || run.Answer == "" || run.SandboxID == j.id {
		t.Fatalf("the run ended %s with %q on %s (exit %d): %s", run.State, run.Answer, run.SandboxID, res.exit, res.problem())
	}
	t.Logf("metric desktop_run_one_call_s=%.1f", res.elapsed.Seconds())
	eventually(t, "the run's desktop closing", 2*time.Minute, time.Second, func() (bool, string) {
		v := j.view(t, run.SandboxID)
		if v.State == "closed" && (v.Outcome == nil || v.Outcome.Code != "run_ended") {
			t.Fatalf("the desktop closed with outcome %+v, want run_ended", v.Outcome)
		}
		return v.State == "closed", v.State
	})
	after := desktopRunFrom(t, j.tg.ok(t, time.Minute, "sandbox", "desktop", "runs", "get", run.SandboxID, run.ID))
	if after.State != "succeeded" || after.Answer != run.Answer {
		t.Errorf("after the close the run is %s with %q", after.State, after.Answer)
	}
}

// oneCallRunFiles has a run save a file in its output folder and gets it
// with the answer, and again once the desktop is gone.
func (j *desktopRunsJourney) oneCallRunFiles(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "with-the-run")
	res := j.tg.run(t, desktopRunWait, "sandbox", "desktop", "run", "--goal", "Play the script for "+j.marker+".",
		"--integration", j.integration, "--model", desktopRunFilesModel, "--network", "none", "--label", "e2ej="+j.label, "--output-dir", first)
	if res.exit != 0 && strings.Contains(string(res.stderr), "output-dir") {
		t.Skip("this release's CLI saves no run files")
	}
	var run struct {
		ID        string `json:"id"`
		SandboxID string `json:"sandbox_id"`
		State     string `json:"state"`
		Answer    string `json:"answer"`
		Files     []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"url"`
		} `json:"files"`
		FilesError    string `json:"files_error"`
		FilesExpireAt string `json:"files_expire_at"`
	}
	if err := json.Unmarshal(res.stdout, &run); err != nil || run.SandboxID == "" {
		t.Fatalf("the run printed no session (exit %d, %v): %s", res.exit, err, res.problem())
	}
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+run.SandboxID, nil, j.key) })
	if strings.Contains(run.Answer, "files=off") {
		t.Skip("run files are switched off here")
	}
	const name = "q4/leads.csv"
	want := j.marker + "\n"
	if res.exit != 0 || run.State != "succeeded" || len(run.Files) != 1 || run.Files[0].Name != name || run.Files[0].Size != int64(len(want)) ||
		run.FilesExpireAt == "" {
		t.Fatalf("the run ended %s with %q, files %+v (%s) and exit %d: %s", run.State, run.Answer, run.Files, run.FilesError, res.exit, res.problem())
	}
	if got, err := os.ReadFile(filepath.Join(first, filepath.FromSlash(name))); err != nil || string(got) != want {
		t.Errorf("--output-dir saved %q, %v", got, err)
	}
	eventually(t, "the run's desktop closing", 2*time.Minute, time.Second, func() (bool, string) {
		v := j.view(t, run.SandboxID)
		return v.State == "closed", v.State
	})
	later := filepath.Join(dir, "later")
	j.tg.ok(t, time.Minute, "sandbox", "desktop", "runs", "download", run.SandboxID, run.ID, "--output-dir", later)
	if got, err := os.ReadFile(filepath.Join(later, filepath.FromSlash(name))); err != nil || string(got) != want {
		t.Errorf("runs download saved %q, %v", got, err)
	}
	if res := j.tg.apiCall(http.MethodGet, run.Files[0].URL, nil, ""); res.err == nil && res.status == http.StatusOK {
		t.Error("the file was served without a key")
	}
}

// batchWithFiles gives each of two runs a file of one upload, saves what they
// left, and sets and removes a schedule.
func (j *desktopRunsJourney) batchWithFiles(t *testing.T) {
	in := filepath.Join(t.TempDir(), "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	inputs := []map[string]string{{"file": "a.csv"}, {"file": "b.csv"}}
	for _, input := range inputs {
		if err := os.WriteFile(filepath.Join(in, input["file"]), []byte(j.marker+" "+input["file"]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	run := []string{"--integration", j.integration, "--model", desktopRunInputModel, "--network", "none", "--label", "e2ej=" + j.label, "--file", in}
	res := j.tg.run(t, time.Minute, append([]string{"sandbox", "desktop", "batches", "create", "--inputs", string(list),
		"--goal", "Play the script for " + j.marker + " with in/{{file}}."}, run...)...)
	if out := string(res.stderr) + string(res.stdout); res.exit != 0 && (strings.Contains(out, "usage: ") || strings.Contains(out, `unknown sandbox desktop subcommand "batches"`) ||
		strings.Contains(out, "desktop_run_batches_unavailable") ||
		strings.Contains(out, "sandbox_desktop_run_unavailable")) {
		t.Skip("desktop run batches or files are not served here")
	}
	var batch struct {
		ID    string `json:"id"`
		State string `json:"state"`
		Runs  struct {
			Succeeded int `json:"succeeded"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(res.stdout, &batch); err != nil || res.exit != 0 || batch.ID == "" {
		t.Fatalf("the batch did not start (exit %d, %v): %s", res.exit, err, res.problem())
	}
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodPost, "/v1/desktop-run-batches/"+batch.ID+"/cancel", nil, j.key) })
	eventually(t, "the batch finishing", desktopRunWait, 2*time.Second, func() (bool, string) {
		res := j.tg.ok(t, time.Minute, "sandbox", "desktop", "batches", "get", batch.ID)
		if err := json.Unmarshal(res.stdout, &batch); err != nil {
			t.Fatalf("read the batch: %v %s", err, res.stdout)
		}
		return batch.State == "finished", string(res.stdout)
	})
	if batch.Runs.Succeeded != len(inputs) {
		t.Fatalf("%d of %d runs succeeded", batch.Runs.Succeeded, len(inputs))
	}
	out := t.TempDir()
	j.tg.ok(t, time.Minute, "sandbox", "desktop", "batches", "download", batch.ID, "--output-dir", out)
	for i, input := range inputs {
		name, want := input["file"], j.marker+" "+input["file"]+"\n"
		if got, err := os.ReadFile(filepath.Join(out, strconv.Itoa(i+1), name)); err != nil || string(got) != want {
			t.Errorf("run %d left %q in %s, %v; want %q", i+1, got, name, err, want)
		}
	}

	schedule := "e2e-" + j.label
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/desktop-run-schedules/"+schedule, nil, j.key) })
	j.tg.ok(t, time.Minute, append([]string{"sandbox", "desktop", "schedules", "set", schedule, "--cron", "0 0 1 1 *", "--paused",
		"--goal", "Play the script for " + j.marker + " with in/a.csv."}, run...)...)
	if res := j.tg.ok(t, time.Minute, "sandbox", "desktop", "schedules", "get", schedule); !strings.Contains(string(res.stdout), `"paused"`) {
		t.Errorf("the schedule reads %s", res.stdout)
	}
	j.tg.ok(t, time.Minute, "sandbox", "desktop", "schedules", "rm", schedule)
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
	j.sh(t, "echo "+value+" > /tmp/e2e-desktop-value")
	res := j.tg.run(t, desktopRunWait, "sandbox", "desktop", "run", j.id, "--integration", integration, "--model", model,
		"--max-steps", "12", "--goal", "In the open terminal window run: clear; cat /tmp/e2e-desktop-value . Then answer with the 8 characters it printed.")
	run := desktopRunFrom(t, res)
	if run.State != "succeeded" || !strings.Contains(run.Answer, value) {
		t.Fatalf("%s: %s after %d steps, answer %q, want %s; error %+v", model, run.State, run.Steps, run.Answer, value, run.Error)
	}
	t.Logf("metric desktop_run_real_s=%.1f", res.elapsed.Seconds())
}

// desktopPerson is a VNC client on the desktop's interactive live view, as
// the noVNC page is.
type desktopPerson struct{ conn *websocket.Conn }

// takeOver opens the interactive live view (`gregale sandbox session
// watch`) and shakes hands with its VNC server.
func (j *desktopRunsJourney) takeOver(t *testing.T) *desktopPerson {
	t.Helper()
	res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+j.id+"/ports/6080", nil, j.key)
	if problemCode(res.body) == "sandbox_previews_off" {
		t.Skip("preview URLs are off on this installation; nobody can take the desktop over")
	}
	var view struct {
		URL          string `json:"url"`
		PreviewToken string `json:"preview_token"`
	}
	if res.err != nil || res.status != http.StatusOK || json.Unmarshal(res.body, &view) != nil || view.PreviewToken == "" {
		t.Fatalf("the interactive view: %s", j.tg.redact(res.String()))
	}
	j.tg.addSensitive(view.PreviewToken)
	socket := "ws" + strings.TrimPrefix(strings.TrimSuffix(view.URL, "/"), "http") + "/websockify"
	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second, Subprotocols: []string{"binary"}}
	conn, _, status, err := wsDial(&dialer, socket, http.Header{"Authorization": {"Bearer " + view.PreviewToken}})
	if err != nil {
		t.Fatalf("open the live view's socket: %v (%s)", err, status)
	}
	t.Cleanup(func() { _ = conn.Close() })
	p := &desktopPerson{conn: conn}
	if err := p.handshake(); err != nil {
		t.Fatalf("VNC handshake over the live view: %v", err)
	}
	return p
}

// handshake is RFB 3.8's (RFC 6143 §7.1–7.3) without a password: the
// preview token is what lets a viewer in.
func (p *desktopPerson) handshake() error {
	_ = p.conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	in := &wsBytes{conn: p.conn}
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(in, b)
		return b, err
	}
	version, err := read(12)
	if err != nil {
		return fmt.Errorf("server version: %w", err)
	}
	if !bytes.HasPrefix(version, []byte("RFB 003.")) {
		return fmt.Errorf("server version %q", version)
	}
	if err := p.send([]byte("RFB 003.008\n")); err != nil {
		return err
	}
	count, err := read(1)
	if err != nil {
		return fmt.Errorf("security types: %w", err)
	}
	types, err := read(int(count[0]))
	if err != nil {
		return fmt.Errorf("security types: %w", err)
	}
	if !bytes.Contains(types, []byte{1}) {
		return fmt.Errorf("security types %v have no None", types)
	}
	if err := p.send([]byte{1}); err != nil {
		return err
	}
	result, err := read(4)
	if err != nil {
		return fmt.Errorf("security result: %w", err)
	}
	if !bytes.Equal(result, make([]byte, 4)) {
		return fmt.Errorf("security result %v", result)
	}
	// ClientInit asks for a shared desktop; ServerInit is 24 bytes and its
	// name, which nothing here needs.
	if err := p.send([]byte{1}); err != nil {
		return err
	}
	if _, err := read(24); err != nil {
		return fmt.Errorf("server init: %w", err)
	}
	return nil
}

func (p *desktopPerson) send(b []byte) error { return p.conn.WriteMessage(websocket.BinaryMessage, b) }

// typeLine presses line's keys and Return, one at a time. A printable
// ASCII character's keysym is its code.
func (p *desktopPerson) typeLine(t *testing.T, line string) {
	t.Helper()
	keys := make([]uint32, 0, len(line)+1)
	for _, c := range line {
		keys = append(keys, uint32(c))
	}
	for _, key := range append(keys, 0xff0d) {
		for _, down := range []byte{1, 0} {
			if err := p.send(binary.BigEndian.AppendUint32([]byte{4, down, 0, 0}, key)); err != nil {
				t.Fatalf("type in the live view: %v", err)
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// leave closes the view, which hands the desktop back.
func (p *desktopPerson) leave() {
	_ = p.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(5*time.Second))
	_ = p.conn.Close()
}

// wsBytes reads a WebSocket's messages as one stream.
type wsBytes struct {
	conn *websocket.Conn
	rest []byte
}

func (r *wsBytes) Read(b []byte) (int, error) {
	for len(r.rest) == 0 {
		_, msg, err := r.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		r.rest = msg
	}
	n := copy(b, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}
