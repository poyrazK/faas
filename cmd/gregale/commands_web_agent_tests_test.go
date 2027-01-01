package main_test

// adr: 20261223163000

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// webAgentTestsAPI keeps an agent's tests and answers a run that finishes at
// the second look.
type webAgentTestsAPI struct {
	tests []api.WebAgentTest
	sent  api.StartWebAgentTestRequest
	run   api.WebAgentTestRun
	looks int
}

func (a *webAgentTestsAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch call := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/v1/apps/support/web-agent"); call {
	case "GET /tests":
		if a.tests == nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"status":404,"code":"not_found"}`)
			return
		}
		reply(api.WebAgentTestList{Items: a.tests})
	case "PUT /tests":
		var list api.WebAgentTestList
		_ = json.NewDecoder(r.Body).Decode(&list)
		a.tests = list.Items
		reply(list)
	case "POST /test-runs":
		_ = json.NewDecoder(r.Body).Decode(&a.sent)
		reply(api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestQueued, Results: a.run.Results})
	case "GET /test-runs":
		reply(api.WebAgentTestRunList{Items: []api.WebAgentTestRun{{ID: "r1"}}})
	case "GET /test-runs/r1":
		if a.looks++; a.looks < 2 {
			reply(api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestRunning})
			return
		}
		reply(a.run)
	default:
		w.WriteHeader(http.StatusTeapot)
		_, _ = fmt.Fprint(w, call)
	}
}

func serveWebAgentTests(t *testing.T) *webAgentTestsAPI {
	t.Helper()
	a := &webAgentTestsAPI{}
	srv := httptest.NewServer(a)
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	t.Chdir(t.TempDir())
	t.Cleanup(main.SetWebAgentTestPollForTest(time.Millisecond))
	return a
}

func webAgentTestsCmd(args ...string) int {
	return main.CmdWebAgents(append(append([]string{"tests"}, args...), "--app", "support"))
}

func TestCmdWebAgentTestsKeepsTheList(t *testing.T) {
	a := serveWebAgentTests(t)
	out := captureAddDatadogStdout(t)
	if webAgentTestsCmd("list") != 0 || !strings.Contains(out.String(), "No tests yet") {
		t.Fatalf("list of none:\n%s", out)
	}
	for _, args := range [][]string{{"add", "Do you ship?"}, {"add", "Where are you?"}, {"add", "do you ship?", "--expect", "Two days"}} {
		if code := webAgentTestsCmd(args...); code != 0 {
			t.Fatalf("%v = %d\n%s", args, code, out)
		}
	}
	if len(a.tests) != 2 || a.tests[0].Expect != "Two days" {
		t.Fatalf("tests = %+v; asking the same again changes what is expected", a.tests)
	}
	if code := webAgentTestsCmd("remove", "3"); code == 0 {
		t.Error("removed a test that is not there")
	}
	if code := webAgentTestsCmd("remove", "2"); code != 0 || len(a.tests) != 1 {
		t.Errorf("remove = %d, tests %+v", code, a.tests)
	}
}

func TestCmdWebAgentTestsRun(t *testing.T) {
	now := time.Now()
	results := []api.WebAgentTestResult{{WebAgentTest: api.WebAgentTest{Question: "Do you ship?", Expect: "Two days"}, State: api.WebAgentTestFailed, Answer: "Yes.\x1b[2J", Reason: "It does not say when."},
		{WebAgentTest: api.WebAgentTest{Question: "Where?"}, State: api.WebAgentTestPassed, Answer: "Oslo"}}
	for name, tc := range map[string]struct {
		run  api.WebAgentTestRun
		code int
		says []string
	}{
		"failed": {api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestFailed, Results: results, Publish: true, FinishedAt: &now}, 1,
			[]string{"FAIL  Do you ship?", "expects: Two days", "why: It does not say when.", "1 of 2 passed", "not published"}},
		"published": {api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestPassed, Results: results[1:], Publish: true, PublishedRevision: 5, FinishedAt: &now}, 0,
			[]string{"pass  Where?", "1 of 1 passed", "revision 5"}},
		"not finished": {api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestError, Results: results[:1], Detail: "update it with gregale agent update", FinishedAt: &now}, 1,
			[]string{"gregale agent update"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := serveWebAgentTests(t)
			a.run = tc.run
			out := captureAddDatadogStdout(t)
			if code := webAgentTestsCmd("run", "--greeting", "Ahoy", "--publish"); code != tc.code {
				t.Fatalf("run = %d\n%s", code, out)
			}
			if !a.sent.Publish || a.sent.Settings.Greeting == nil || *a.sent.Settings.Greeting != "Ahoy" || a.sent.Settings.Name != nil {
				t.Errorf("sent %+v", a.sent)
			}
			for _, want := range tc.says {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out.String(), "\x1b[2J") {
				t.Error("an answer reached the terminal as it is")
			}
			if code := webAgentTestsCmd("get"); code != tc.code {
				t.Errorf("get = %d", code)
			}
		})
	}
}

func TestCmdWebAgentTestsRefusesBeforeCalling(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown":           {"paint"},
		"add nothing":       {"add"},
		"add both":          {"add", "x", "--missed"},
		"expect for missed": {"add", "--missed", "--expect", "x"},
		"publish nothing":   {"run", "--publish"},
		"remove by name":    {"remove", "Where?"},
	} {
		t.Run(name, func(t *testing.T) {
			a := serveWebAgentTests(t)
			_ = captureAddDatadogStdout(t)
			if code := webAgentTestsCmd(args...); code == 0 || a.tests != nil || a.looks != 0 || a.sent.Publish {
				t.Errorf("%v = %d", args, code)
			}
		})
	}
	a := serveWebAgentTests(t)
	a.run = api.WebAgentTestRun{ID: "r1", State: api.WebAgentTestPassed, FinishedAt: new(time.Now())}
	_ = captureAddDatadogStdout(t)
	if code := webAgentTestsCmd("run"); code != 0 || a.sent.Settings != (api.WebAgentSettingsChange{}) {
		t.Errorf("a run without changes = %d, sent %+v", code, a.sent)
	}
}
