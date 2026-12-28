// adr: 20261223090000
package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const explainedIssue = "28ad5060-28e6-4ba5-ac6a-9990691c11c3"

// explainWait runs issues explain --wait against polls, one status and body
// for each read of the explanation.
func explainWait(t *testing.T, polls []string) (code, reads int, output string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"run","state":"queued"}`))
			return
		}
		body := polls[min(reads, len(polls)-1)]
		reads++
		switch body {
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"status":500,"code":"internal"}`))
		case "404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"status":404,"code":"issue_explanation_not_found"}`))
		default:
			_, _ = w.Write([]byte(body))
		}
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")
	previousOut, previousPoll := osStdout, issueExplainPoll
	var out bytes.Buffer
	osStdout, issueExplainPoll = &out, time.Millisecond
	t.Cleanup(func() { osStdout, issueExplainPoll = previousOut, previousPoll })
	code = cmdIssueExplain("explain", []string{explainedIssue, "--app", "my-api", "--wait"})
	return code, reads, out.String()
}

func TestIssueExplainWaitOutlivesAFailedRead(t *testing.T) {
	done := `{"id":"run","state":"succeeded","answer":{"summary":"It fails","cause":"No check","confidence":"low","evidence":[]}}`
	if code, _, out := explainWait(t, []string{"500", done}); code != 0 || !strings.Contains(out, "It fails") {
		t.Fatalf("after a 500: exit %d\n%s", code, out)
	}
	if code, reads, _ := explainWait(t, []string{"404", done}); code == 0 || reads != 1 {
		t.Fatalf("after a 404: exit %d, %d reads", code, reads)
	}
}

func TestIssueExplanationKeepsLineBreaks(t *testing.T) {
	var out bytes.Buffer
	renderIssueExplanation(&out, api.IssueExplanation{ID: "run", State: api.IssueExplanationSucceeded, Answer: &api.IssueExplanationAnswer{
		Summary: "It fails", Cause: "First\n\nSecond\x1b[31m", Confidence: "low",
		Evidence:  []api.IssueExplanationEvidence{{Source: "code", Reference: "a.go:1", Detail: "one\ntwo"}},
		NextSteps: []string{"do\nthis"}}})
	for _, want := range []string{"Cause\n  First\n  \n  Second\\x1b[31m\n", "  - [code] a.go:1: one\n    two\n", "  - do\n    this\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
}
