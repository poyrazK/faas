package journeys

// adr: 20261027090013 step 14 — preset code-interpreter: Python cells in
// Jupyter kernels that keep their state between runs.

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

const sandboxCodeInterpreterCapability = "sandbox-code-interpreter"

// codeClient waits for a cell's own timeout_ms (at most 120 s here) and for
// the kernel's start, which the timeout does not count.
var codeClient = &http.Client{Timeout: 3 * time.Minute, CheckRedirect: httpClient.CheckRedirect}

// codeResult is one rich output of a run, as MIME type to value.
type codeResult struct {
	Data         map[string]json.RawMessage `json:"data"`
	IsMainResult bool                       `json:"is_main_result"`
}

// codeExecution is POST /v1/sandboxes/{id}/code.
type codeExecution struct {
	Results []codeResult `json:"results"`
	Logs    struct {
		Stdout []string `json:"stdout"`
	} `json:"logs"`
	Error *struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"error"`
	TimedOut bool `json:"timed_out"`
}

// value is the text/plain of the run's value, or "" when it has none.
func (e codeExecution) value() string {
	for _, r := range e.Results {
		if r.IsMainResult {
			var s string
			_ = json.Unmarshal(r.Data["text/plain"], &s)
			return s
		}
	}
	return ""
}

// runCode runs one cell and fails the step unless the API answered.
func (j *sandboxJourney) runCode(t *testing.T, id, token string, body map[string]any) codeExecution {
	t.Helper()
	res := j.dataVia(codeClient, http.MethodPost, id, token, "/code", nil, body)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("run %q: %s", body["code"], j.tg.redact(res.String()))
	}
	var out codeExecution
	if err := json.Unmarshal(res.body, &out); err != nil {
		t.Fatalf("decode the run of %q: %v: %s", body["code"], err, tail(string(res.body), 300))
	}
	return out
}

// codeLanguages runs a cell of each language but Python, and one with its own
// environment (ADR-20270101094500).
func (j *sandboxJourney) codeLanguages(t *testing.T, id, token string) {
	t.Helper()
	j.runCode(t, id, token, map[string]any{"code": "let n: number = 41", "language": "typescript"})
	if got := j.runCode(t, id, token, map[string]any{"code": "n + 1", "language": "javascript"}); got.value() != "42" {
		t.Errorf("n + 1 in JavaScript = %+v, want 42", got)
	}
	got := j.runCode(t, id, token, map[string]any{"code": "echo $RUN_NAME", "language": "bash", "envs": map[string]string{"RUN_NAME": "journey"}})
	if got.Error != nil || strings.TrimSpace(strings.Join(got.Logs.Stdout, "")) != "journey" {
		t.Errorf("echo $RUN_NAME in Bash = %+v, want journey", got)
	}
}

// codeInterpreter: a code-interpreter session keeps Python state between
// runs, answers output, values, charts and errors, survives a run past its
// timeout, and keeps contexts apart. Where the account's capability view
// hides the preset, a create is refused and the rest skips.
func (j *sandboxJourney) codeInterpreter(t *testing.T) {
	create := map[string]any{"preset": "code-interpreter"}
	if j.storageHidden(t, sandboxCodeInterpreterCapability) {
		res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", create, j.key)
		if res.err != nil {
			t.Fatalf("create: %v", res.err)
		}
		if res.status/100 == 2 {
			var v sandboxView
			if json.Unmarshal(res.body, &v) == nil && v.ID != "" {
				j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+v.ID, nil, j.key)
			}
		}
		if code := problemCode(res.body); code != "sandbox_unsupported" {
			t.Fatalf("hidden, a code-interpreter create = %d %s; want sandbox_unsupported", res.status, tail(string(res.body), 300))
		}
		t.Skipf("capability %s is not released to this account; its create is refused", sandboxCodeInterpreterCapability)
	}

	start := time.Now()
	id := j.createSession(t, create)
	token := j.waitReady(t, id)
	ready := time.Since(start)
	first := j.runCode(t, id, token, map[string]any{"code": "x = 41\nprint('hello')"})
	t.Logf("session ready in %s, first result after %s", ready.Round(time.Millisecond), time.Since(start).Round(time.Millisecond))
	if first.Error != nil || strings.Join(first.Logs.Stdout, "") != "hello\n" {
		t.Errorf("the first run = %+v, want stdout hello", first)
	}
	if got := j.runCode(t, id, token, map[string]any{"code": "x + 1"}); got.value() != "42" {
		t.Errorf("x + 1 in a second run = %+v, want 42", got)
	}

	chart := j.runCode(t, id, token, map[string]any{
		"code":       "import pandas as pd\nimport matplotlib.pyplot as plt\npd.DataFrame({'a': [1, 3, 2]}).plot()\nplt.show()",
		"timeout_ms": 120000,
	})
	if chart.Error != nil || !slices.ContainsFunc(chart.Results, func(r codeResult) bool { return len(r.Data["image/png"]) > 2 }) {
		t.Errorf("a pandas plot answered %d results and error %+v, want a PNG", len(chart.Results), chart.Error)
	}

	if got := j.runCode(t, id, token, map[string]any{"code": "1 / 0"}); got.Error == nil || got.Error.Name != "ZeroDivisionError" {
		t.Errorf("1 / 0 = %+v, want a ZeroDivisionError", got.Error)
	}
	if got := j.runCode(t, id, token, map[string]any{"code": "import time\ntime.sleep(60)", "timeout_ms": 2000}); !got.TimedOut {
		t.Errorf("a 60 s run with a 2 s timeout = %+v, want timed_out", got)
	}
	if got := j.runCode(t, id, token, map[string]any{"code": "x"}); got.value() != "41" {
		t.Errorf("x after an interrupted run = %+v, want 41", got)
	}

	res := j.dataVia(codeClient, http.MethodPost, id, token, "/code/contexts", nil, map[string]any{})
	var second struct {
		ID string `json:"id"`
	}
	if res.err != nil || res.status != http.StatusCreated || json.Unmarshal(res.body, &second) != nil || second.ID == "" {
		t.Fatalf("create a code context: %s", j.tg.redact(res.String()))
	}
	if got := j.runCode(t, id, token, map[string]any{"code": "x", "context": second.ID}); got.Error == nil || got.Error.Name != "NameError" {
		t.Errorf("x in a second context = %+v, want a NameError", got)
	}
	j.codeLanguages(t, id, token)
	j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
}
