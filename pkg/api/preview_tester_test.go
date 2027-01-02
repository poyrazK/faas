package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20270101160000
func TestReadPreviewTestReport(t *testing.T) {
	report, err := api.ReadPreviewTestReport([]byte(`{"summary":" Two things broke. ","tasks":[{"task":"Buy","result":"exploded","note":""}],"problems":[
{"title":"Small","severity":"low","steps":[],"screenshot":7},{"title":"Big","severity":"high","steps":["Open | it"],"screenshot":1}]}`), 2)
	if err != nil {
		t.Fatal(err)
	}
	if report.Summary != "Two things broke." || report.Tasks[0].Result != api.PreviewTaskNotTested {
		t.Errorf("report = %+v", report)
	}
	if report.Problems[0].Title != "Big" || report.Problems[0].Picture != 1 || report.Problems[1].Picture != 0 {
		t.Errorf("problems = %+v; want the worst first and no picture that was not taken", report.Problems)
	}
	if _, err := api.ReadPreviewTestReport([]byte(`{"summary":3}`), 0); err == nil {
		t.Error("read a report of another shape")
	}
}

func TestPreviewTestOutcome(t *testing.T) {
	task := func(results ...string) (out []api.PreviewTaskResult) {
		for _, r := range results {
			out = append(out, api.PreviewTaskResult{Result: r})
		}
		return out
	}
	for name, tc := range map[string]struct {
		report api.PreviewTestReport
		want   string
	}{
		"worked":               {api.PreviewTestReport{Tasks: task(api.PreviewTaskWorked, api.PreviewTaskNotTested)}, api.PreviewTestPassed},
		"broken task":          {api.PreviewTestReport{Tasks: task(api.PreviewTaskWorked, api.PreviewTaskBroken)}, api.PreviewTestProblems},
		"a problem":            {api.PreviewTestReport{Tasks: task(api.PreviewTaskWorked), Problems: []api.PreviewTestProblem{{Title: "x"}}}, api.PreviewTestProblems},
		"failed requests":      {api.PreviewTestReport{Tasks: task(api.PreviewTaskWorked), ServerErrors: []api.PreviewServerError{{Route: "GET /", Errors: 1}}}, api.PreviewTestProblems},
		"only failed requests": {api.PreviewTestReport{ServerErrors: []api.PreviewServerError{{Route: "GET /", Errors: 1}}}, api.PreviewTestProblems},
		"nothing tried":        {api.PreviewTestReport{Tasks: task(api.PreviewTaskNotTested)}, api.PreviewTestFailed},
	} {
		if got, _ := tc.report.Outcome(); got != tc.want {
			t.Errorf("%s = %s, want %s", name, got, tc.want)
		}
	}
}

func TestPreviewTestMarkdown(t *testing.T) {
	got := api.PreviewTest{ID: "t1", App: "shop", State: api.PreviewTestProblems, CommitSHA: strings.Repeat("a", 40), Report: api.PreviewTestReport{
		Tasks:    []api.PreviewTaskResult{{Task: "Buy | pay", Result: api.PreviewTaskBroken}},
		Problems: []api.PreviewTestProblem{{Title: "@everyone <img src=x>", Severity: "high", Steps: []string{"Press Pay"}}}}}.Markdown()
	for _, want := range []string{"found 1 problem", "1. Press Pay", "commit aaaaaaa", "gregale preview test get t1 --app shop"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"<img", "@everyone <", "Buy | pay"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q is not escaped in:\n%s", bad, got)
		}
	}
}

func TestPreviewTestMarkdownNamesFailedRequests(t *testing.T) {
	r := api.PreviewTestReport{Tasks: []api.PreviewTaskResult{{Task: "Buy", Result: api.PreviewTaskWorked}}, ServerErrors: []api.PreviewServerError{{Route: "POST /cart", Errors: 2}}}
	state, _ := r.Outcome()
	got := api.PreviewTest{State: state, Report: r}.Markdown()
	if strings.Contains(got, "nothing broken") || !strings.Contains(got, "some requests failed") || !strings.Contains(got, "POST /cart (2)") {
		t.Errorf("the headline hides the failed requests:\n%s", got)
	}
}

func TestPreviewTesterRequests(t *testing.T) {
	ok := api.SetPreviewTesterRequest{IntegrationID: "i", Model: "m"}
	if err := ok.Normalize(); err != nil || ok.Automatic != api.PreviewTesterOff || ok.MaxSteps != api.PreviewTestStepsDefault {
		t.Errorf("defaults = %+v, %v", ok, err)
	}
	for name, bad := range map[string]api.SetPreviewTesterRequest{
		"no model":  {IntegrationID: "i"},
		"automatic": {IntegrationID: "i", Model: "m", Automatic: "daily"},
		"steps":     {IntegrationID: "i", Model: "m", MaxSteps: api.SandboxDesktopRunMaxSteps + 1},
		"task":      {IntegrationID: "i", Model: "m", Tasks: []string{" "}},
		"login":     {IntegrationID: "i", Model: "m", Logins: []api.PreviewTesterLogin{{Name: "a"}}},
		"tasks":     {IntegrationID: "i", Model: "m", Tasks: strings.Split(strings.Repeat("x,", api.PreviewTestTasksMax)+"x", ",")},
	} {
		if bad.Normalize() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if (&api.CreatePreviewTestRequest{PullRequest: -1}).Normalize() == nil {
		t.Error("accepted pull request -1")
	}
}
