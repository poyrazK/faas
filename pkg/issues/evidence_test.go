// adr: 20261222120000
package issues

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

var testEvidenceLimits = EvidenceLimits{Frames: 3, Causes: 1, CauseFrames: 1, Breadcrumbs: 1, LogLines: 2, Releases: 1, Routes: 1,
	MessageBytes: 200, FrameBytes: 100, StackBytes: 200, LogLineBytes: 100}

func evidenceDetail() api.IssueDetail {
	return api.IssueDetail{
		Issue:    api.Issue{ID: "issue", Title: "Boom for hidden@example.com", AssigneeAccountID: "secret-assignee"},
		Releases: []api.IssueRelease{{DeploymentID: "new"}, {DeploymentID: "old", CommitSHA: "abc"}},
		Routes:   []api.IssueRouteCount{{Route: "/a", Events: 2}, {Route: "/b", Events: 1}},
		Events: []api.IssueOccurrence{{DeploymentID: "new", VerifiedConsumerID: "secret-customer", VerifiedPlatformTenantID: "secret-tenant",
			RuntimeLogs: &api.IssueRuntimeLogs{Status: api.IssueRuntimeLogsAttached, Lines: []api.IssueRuntimeLogLine{{Line: "first"}, {Line: "second"}, {Line: "mail hidden@example.com"}}},
			IssueEvent: api.IssueEvent{ExceptionType: "TypeError", Message: strings.Repeat("m", 300), FrameOrder: "oldest-first",
				Causes: []api.IssueCause{{ExceptionType: "Inner", Frames: []api.IssueFrame{{File: "db.js", InApp: true}}}, {ExceptionType: "Deepest"}},
				Frames: []api.IssueFrame{{File: "main.js", InApp: true}, {File: "lib1.js"}, {File: "handler.js", InApp: true}, {File: "lib2.js"}, {File: "throw.js"}}}}},
	}
}

func TestBuildEvidenceBoundsRedactsAndNamesOmissions(t *testing.T) {
	d := evidenceDetail()
	e := BuildEvidence(d, &d.Releases[1], testEvidenceLimits)
	var files []string
	for _, f := range e.Latest.Frames {
		files = append(files, f.File)
	}
	if want := []string{"throw.js", "handler.js", "main.js"}; !slices.Equal(files, want) {
		t.Errorf("frames = %v, want %v", files, want)
	}
	if e.FirstRelease == nil || e.FirstRelease.DeploymentID != "old" || len(e.Releases) != 1 || len(e.Routes) != 1 {
		t.Errorf("release or route evidence = %+v", e)
	}
	if len(e.Latest.Causes) != 1 || len(e.Latest.Logs) != 2 || e.Latest.Logs[0].Line != "second" {
		t.Errorf("causes or newest log lines lost: %+v", e.Latest)
	}
	for _, kind := range []string{"releases", "routes", "frames", "causes", "runtime_logs", "long_text"} {
		if !slices.Contains(e.Omitted, kind) {
			t.Errorf("omission of %s not reported in %v", kind, e.Omitted)
		}
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "hidden@") || strings.Contains(string(raw), "secret-") {
		t.Errorf("evidence leaked personal data or identities: %s", raw)
	}
	if d.Events[0].Frames[0].File != "main.js" {
		t.Error("projection reordered the caller's frames")
	}
}

func TestBuildEvidenceWithoutOccurrence(t *testing.T) {
	e := BuildEvidence(api.IssueDetail{}, nil, testEvidenceLimits)
	if e.Latest != nil || !slices.Contains(e.Omitted, "latest_occurrence") || !slices.Contains(e.Omitted, "first_release") {
		t.Fatalf("missing evidence not named: %+v", e)
	}
}

func TestFirstReleaseFollowsCursorAndStops(t *testing.T) {
	last := api.IssueDetail{Releases: []api.IssueRelease{{DeploymentID: "middle"}, {DeploymentID: "oldest"}}}
	got, err := FirstRelease(api.IssueDetail{NextReleaseCursor: "c", Releases: []api.IssueRelease{{DeploymentID: "new"}}},
		func(string) (api.IssueDetail, error) { return last, nil })
	if err != nil || got == nil || got.DeploymentID != "oldest" {
		t.Fatalf("first release = %+v, %v", got, err)
	}
	pages := 0
	got, err = FirstRelease(api.IssueDetail{NextReleaseCursor: "c"}, func(string) (api.IssueDetail, error) {
		pages++
		return api.IssueDetail{NextReleaseCursor: "c", Releases: []api.IssueRelease{{DeploymentID: "x"}}}, nil
	})
	if err != nil || got != nil || pages != evidenceReleasePages {
		t.Fatalf("unbounded or guessed first release: %+v, %v after %d pages", got, err, pages)
	}
}

func TestEvidenceRecoversPythonOrderAndRaisingFrame(t *testing.T) {
	var stack strings.Builder
	stack.WriteString("Traceback (most recent call last):\n")
	for i := range api.IssueMaxFrames + 5 {
		fmt.Fprintf(&stack, "  File \"app%d.py\", line %d, in f\n", i, i+1)
	}
	d := api.IssueDetail{Events: []api.IssueOccurrence{{IssueEvent: api.IssueEvent{StackTrace: stack.String(), Frames: ParseStack(stack.String())}}}}
	got := BuildEvidence(d, nil, testEvidenceLimits).Latest
	want := fmt.Sprintf("app%d.py", api.IssueMaxFrames+4)
	if got.FrameOrder != "newest-first" || got.Frames[0].File != want {
		t.Errorf("first frame = %+v (%s), want the raising %s", got.Frames[0], got.FrameOrder, want)
	}
	d.Events[0].StackTrace = ""
	got = BuildEvidence(d, nil, testEvidenceLimits).Latest
	if got.FrameOrder != "unknown" || got.Frames[0].File != "app0.py" || got.Frames[len(got.Frames)-1].File != fmt.Sprintf("app%d.py", api.IssueMaxFrames-1) {
		t.Errorf("unknown order must be named and keep both ends: %+v", got)
	}
}

func TestEvidenceKeepsBothEndsOfUnparsedStack(t *testing.T) {
	d := api.IssueDetail{Impact: api.IssueImpact{UnattributedEvents: 9}, Events: []api.IssueOccurrence{{IssueEvent: api.IssueEvent{StackTrace: "outermost " + strings.Repeat("x", 5000) + " boom.rb:7 (NoMethodError)"}}}}
	e := BuildEvidence(d, nil, testEvidenceLimits)
	if s := e.Latest.StackTrace; !strings.HasPrefix(s, "outermost") || !strings.HasSuffix(s, "(NoMethodError)") || len(s) > 220 {
		t.Errorf("stack ends lost: %q", s)
	}
	if !slices.Contains(e.Omitted, "long_text") || e.Impact.UnattributedEvents != 9 {
		t.Errorf("cut or unattributed impact not reported: %+v", e)
	}
}
