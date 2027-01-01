package journeys

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"
)

// The scripted browser models of the probe's Anthropic stand-in
// (testdata/probe-node/desktop-model.js).
const (
	browserRunSignInModel = "claude-e2e-browser-signin"
	browserRunLookModel   = "claude-e2e-browser-look"
	browserRunSlowModel   = "claude-e2e-browser-slow"
	browserRunPageURL     = "https://example.com/gregale-e2e-run"
)

// browserRunPage signs in with a password it never shows: it answers with
// the password's length and the sum of its characters.
const browserRunPage = `<!doctype html><title>Sign in</title><form id=f><input id=p type=password aria-label="Password"></form><p id=out></p>` +
	`<script>document.getElementById('f').addEventListener('submit',(e)=>{e.preventDefault();const v=document.getElementById('p').value;` +
	`document.getElementById('out').textContent='signed-in:'+v.length+':'+[...v].reduce((n,ch)=>n+ch.charCodeAt(0),0);});</script>`

// signedInText is what browserRunPage shows once value is typed.
func signedInText(value string) string {
	sum := 0
	for _, ch := range value {
		sum += int(ch)
	}
	return fmt.Sprintf("signed-in:%d:%d", len(value), sum)
}

// signInRules mock browserRunPage, and signInLogin is its password as a typed
// credential.
func signInRules() []map[string]any {
	return []map[string]any{{"id": "page", "url": browserRunPageURL + "*", "action": "mock", "status": 200,
		"headers": map[string]string{"Content-Type": "text/html"}, "body": browserRunPage}}
}

func signInLogin(value string) []map[string]any {
	return []map[string]any{{"use": "type", "name": "e2e-login", "hosts": []string{"example.com"}, "value": value}}
}

// TestSandboxBrowserRuns gives web pages goals in one call (POST
// /v1/browser-runs, ADR-20261223230500 §6). The model is the shared probe's
// Anthropic stand-in playing scripted turns, so it needs no provider key.
//
//   - a run signs in to a page with a credential it knows only by name, and
//     neither its answer nor its trace carries the value
//   - its session closes with the run (run_ended) and the run stays readable
//   - a retry with the same Idempotency-Key answers the same run
//   - `gregale sandbox browser run` prints the answer about a public page
//   - a cancelled run's session closes too
func TestSandboxBrowserRuns(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &browserRunsJourney{desktopRunsJourney: desktopRunsJourney{
		sandboxJourney: sandboxJourney{tg: tg, label: tg.slug("sbxbr"), top: t}, marker: "e2e-marker-" + randomHex(t, 12)},
		value: "E2e-" + tg.slug("pw") + "-&<9"}
	s := newStory(t)
	if !s.step("connect_model", j.connectBrowserModel) {
		return
	}
	if !s.step("run_signs_in", j.signIn) {
		return
	}
	if j.signedIn.ID == "" {
		t.Skip("browser runs are not offered here")
	}
	s.check("session_closed_and_run_readable", j.closedAndReadable)
	s.check("retry_answers_the_same_run", j.retry)
	s.check("cli_run", j.cliRun)
	s.check("cancel_closes_the_session", j.cancelCloses)
}

type browserRunsJourney struct {
	desktopRunsJourney
	value string
	// others are more login values no run may carry.
	others   []string
	signedIn browserRunView
	// request and retryKey are the sign-in run's, to send again.
	request  map[string]any
	retryKey string
}

type browserRunView struct {
	desktopRunView
	SandboxID string `json:"sandbox_id"`
	// Recipe is how a repeat went (TestSandboxBrowserRecipes).
	Recipe *struct {
		Revision      int    `json:"revision"`
		State         string `json:"state"`
		StoppedAtStep int    `json:"stopped_at_step"`
		Reason        string `json:"reason"`
	} `json:"recipe"`
}

func (j *browserRunsJourney) connectBrowserModel(t *testing.T) {
	j.key, _ = j.tg.scopedKeyWithID(t, j.top, "sbx-browser-run", "deploy:write", "sandboxes:write")
	j.tg.addSensitive(j.value)
	j.connectModel(t)
}

func browserRunFrom(t *testing.T, raw []byte) browserRunView {
	t.Helper()
	var v browserRunView
	if err := json.Unmarshal(raw, &v); err != nil || v.ID == "" || v.SandboxID == "" {
		t.Fatalf("no run in the answer (%v): %s", err, tail(string(raw), 500))
	}
	return v
}

func (j *browserRunsJourney) body(model, startURL string) map[string]any {
	return map[string]any{"start_url": startURL, "goal": "Play the script for " + j.marker + ".", "integration_id": j.integration,
		"model": model, "labels": map[string]string{"e2ej": j.label}}
}

// closeLater ends the run's session at the journey's end, should the run
// have left it open.
func (j *browserRunsJourney) closeLater(run browserRunView) {
	j.top.Cleanup(func() { j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+run.SandboxID, nil, j.key) })
}

func (j *browserRunsJourney) read(t *testing.T, run browserRunView) browserRunView {
	t.Helper()
	res := j.tg.apiCall(http.MethodGet, "/v1/sandboxes/"+run.SandboxID+"/runs/"+run.ID+"?steps=1", nil, j.key)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("read the run: %s", j.tg.redact(res.String()))
	}
	if carriesAny(res.body, append(j.others, j.value)...) {
		t.Error("the run carries the credential's value")
	}
	return browserRunFrom(t, res.body)
}

// ended waits for the run to end.
func (j *browserRunsJourney) ended(t *testing.T, run browserRunView) browserRunView {
	t.Helper()
	var done browserRunView
	eventually(t, "the run's end", desktopRunWait, 2*time.Second, func() (bool, string) {
		done = j.read(t, run)
		return done.FinishedAt != "", fmt.Sprintf("%s after %d steps", done.State, done.Steps)
	})
	return done
}

// closed waits for the run's session to close because the run ended.
func (j *browserRunsJourney) closed(t *testing.T, run browserRunView) {
	t.Helper()
	eventually(t, "the run's session closing", 2*time.Minute, 2*time.Second, func() (bool, string) {
		v := j.view(t, run.SandboxID)
		if v.State == "closed" && (v.Outcome == nil || v.Outcome.Code != "run_ended") {
			t.Fatalf("the session closed with outcome %+v, want run_ended", v.Outcome)
		}
		return v.State == "closed", v.State
	})
}

func (j *browserRunsJourney) signIn(t *testing.T) {
	j.request, j.retryKey = j.body(browserRunSignInModel, browserRunPageURL), j.label+"-signin"
	j.request["credentials"], j.request["request_rules"] = signInLogin(j.value), signInRules()
	began := time.Now()
	res := j.tg.apiCallWithHeaders(http.MethodPost, "/v1/browser-runs", j.request, j.key, map[string]string{"Idempotency-Key": j.retryKey})
	if res.err != nil || res.status != http.StatusAccepted {
		j.skipUnavailable(t, res)
		if code := problemCode(res.body); slices.Contains([]string{"sandbox_desktop_run_unavailable", "sandbox_browser_request_rules_unavailable",
			"sandbox_unsupported", "agent_limit"}, code) || notReleased(code, res.body) {
			t.Skipf("not offered here: %s", tail(string(res.body), 300))
		}
		t.Fatalf("start the run: %s", j.tg.redact(res.String()))
	}
	run := browserRunFrom(t, res.body)
	j.closeLater(run)
	done := j.ended(t, run)
	t.Logf("metric browser_run_scripted_s=%.1f", time.Since(began).Seconds())
	if want := j.marker + " " + signedInText(j.value); done.State != "succeeded" || done.Answer != want {
		t.Fatalf("the run ended %s with %q, want %q; error %+v", done.State, done.Answer, want, done.Error)
	}
	j.signedIn = done
}

func (j *browserRunsJourney) closedAndReadable(t *testing.T) {
	j.closed(t, j.signedIn)
	run := j.read(t, j.signedIn)
	var members []string
	for _, st := range run.Trace {
		for _, a := range st.Actions {
			members = append(members, a.Member)
			if a.Error != "" {
				t.Errorf("%s failed: %s", a.Member, a.Error)
			}
		}
	}
	if want := []string{"navigate", "type_secret"}; !slices.Equal(members, want) {
		t.Errorf("trace %q, want %q", members, want)
	}
}

func (j *browserRunsJourney) retry(t *testing.T) {
	res := j.tg.apiCallWithHeaders(http.MethodPost, "/v1/browser-runs", j.request, j.key, map[string]string{"Idempotency-Key": j.retryKey})
	if res.err != nil || res.status/100 != 2 {
		t.Fatalf("send the run again: %s", j.tg.redact(res.String()))
	}
	if again := browserRunFrom(t, res.body); again.ID != j.signedIn.ID || again.SandboxID != j.signedIn.SandboxID {
		t.Errorf("the retry opened run %s on %s, want %s on %s", again.ID, again.SandboxID, j.signedIn.ID, j.signedIn.SandboxID)
		j.closeLater(again)
	}
}

func (j *browserRunsJourney) cliRun(t *testing.T) {
	res := j.tg.run(t, desktopRunWait, "sandbox", "browser", "run", "https://example.com/", "--goal", "Play the script for "+j.marker+".",
		"--integration", j.integration, "--model", browserRunLookModel, "--label", "e2ej="+j.label)
	run := browserRunFrom(t, res.stdout)
	j.closeLater(run)
	if want := j.marker + " title=Example Domain"; res.exit != 0 || run.State != "succeeded" || run.Answer != want {
		t.Errorf("exit %d, %s with %q, want %q; error %+v", res.exit, run.State, run.Answer, want, run.Error)
	}
	got := browserRunFrom(t, j.tg.ok(t, time.Minute, "sandbox", "browser", "runs", "get", run.SandboxID, run.ID).stdout)
	if got.ID != run.ID || len(got.Trace) != 1 {
		t.Errorf("runs get answered run %s with %d steps of trace, want %s with 1", got.ID, len(got.Trace), run.ID)
	}
}

func (j *browserRunsJourney) cancelCloses(t *testing.T) {
	res := j.tg.apiCall(http.MethodPost, "/v1/browser-runs", j.body(browserRunSlowModel, "https://example.com/"), j.key)
	if res.err != nil || res.status != http.StatusAccepted {
		t.Fatalf("start the run: %s", j.tg.redact(res.String()))
	}
	run := browserRunFrom(t, res.body)
	j.closeLater(run)
	eventually(t, "the run's first turn", 2*time.Minute, time.Second, func() (bool, string) {
		v := j.read(t, run)
		return v.Steps > 0, v.State
	})
	cancelled := browserRunFrom(t, j.tg.ok(t, time.Minute, "sandbox", "browser", "runs", "cancel", run.SandboxID, run.ID).stdout)
	if cancelled.State != "cancelled" {
		t.Fatalf("after the cancel the run is %s", cancelled.State)
	}
	j.closed(t, run)
}
