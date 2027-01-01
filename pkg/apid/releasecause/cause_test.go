package releasecause

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

const ordersPatch = "@@ -10,4 +10,5 @@ function list() {\n context\n-old\n+new\n+more\n context\n"

func change(pr int, files ...githubd.CommitFile) Change {
	sha := strings.Repeat(string(rune('a'+pr%6)), 40)
	return Change{Commit: api.ReleaseNotesCommit{SHA: sha, Subject: "s"}, Pull: api.ReleaseNotesPullRequest{Number: pr, Title: "PR"}, Files: files}
}

func raised(file string, line int) Error {
	return NewError(state.ReleaseCauseIssue{ID: "i", Title: "TypeError", Events: 3, Event: api.IssueEvent{Frames: []api.IssueFrame{
		{File: "/app/node_modules/express/router.js", Line: 1}, {File: file, Line: line, InApp: true}}}})
}

// adr: 20270101150000
func TestFind(t *testing.T) {
	orders := githubd.CommitFile{Path: "src/orders.js", Patch: ordersPatch}
	cart := githubd.CommitFile{Path: "src/cart.js", Patch: ordersPatch}
	slow := []api.ReleaseCauseFailure{{Kind: api.ReleaseCauseSlowRoute, Route: "GET /v1/orders/{id}"}}
	for name, tc := range map[string]struct {
		in         Inputs
		status     string
		first      int // the first suspect's pull request
		confidence string
		kind       string
	}{
		"the changed line raised it": {Inputs{Changes: []Change{change(2, cart), change(1, orders)}, Errors: []Error{raised("/app/src/orders.js", 11)}},
			api.ReleaseCauseLikely, 1, api.ReleaseCauseHigh, api.ReleaseCauseErrorLine},
		"another line of the file": {Inputs{Changes: []Change{change(2, cart), change(1, orders)}, Errors: []Error{raised("/app/src/orders.js", 90)}},
			api.ReleaseCauseLikely, 1, api.ReleaseCauseMedium, api.ReleaseCauseErrorFile},
		"a later change moved the lines": {Inputs{Changes: []Change{change(2, githubd.CommitFile{Path: "src/orders.js", Patch: "@@ -1 +1 @@\n+x\n"}), change(1, orders)},
			Errors: []Error{raised("/app/src/orders.js", 11)}}, api.ReleaseCauseUnclear, 2, api.ReleaseCauseMedium, api.ReleaseCauseErrorFile},
		"a compiled file keeps its path": {Inputs{Changes: []Change{change(2, cart), change(1, githubd.CommitFile{Path: "src/orders.ts", Patch: ordersPatch})},
			Errors: []Error{raised("/app/dist/src/orders.js", 11)}}, api.ReleaseCauseLikely, 1, api.ReleaseCauseMedium, api.ReleaseCauseErrorFile},
		"a route name is only a hint": {Inputs{Changes: []Change{change(2, cart), change(1, orders)}, Routes: slow},
			api.ReleaseCauseUnclear, 1, api.ReleaseCauseLow, api.ReleaseCauseRouteFile},
		"the only change": {Inputs{Changes: []Change{change(2, cart)}, Complete: true, OnlyCode: true},
			api.ReleaseCauseLikely, 2, api.ReleaseCauseHigh, api.ReleaseCauseOnlyChange},
		"the only code change beside settings": {Inputs{Changes: []Change{change(2, cart)}, Complete: true},
			api.ReleaseCauseLikely, 2, api.ReleaseCauseMedium, api.ReleaseCauseOnlyChange},
		"changes that were not read": {Inputs{Changes: []Change{change(2)}}, api.ReleaseCauseUnclear, 0, "", ""},
		"nothing touches it": {Inputs{Changes: []Change{change(2, cart), change(1, githubd.CommitFile{Path: "test/orders.js"})}, Complete: true, Routes: slow},
			api.ReleaseCauseUnclear, 0, "", ""},
	} {
		status, suspects := Find(tc.in)
		if status != tc.status || (len(suspects) > 0) != (tc.first > 0) {
			t.Errorf("%s: %s with %+v", name, status, suspects)
			continue
		}
		if tc.first > 0 && (suspects[0].PullRequest != tc.first || suspects[0].Confidence != tc.confidence || suspects[0].Evidence[0].Kind != tc.kind) {
			t.Errorf("%s: first suspect %+v", name, suspects[0])
		}
	}
}

func TestSameFile(t *testing.T) {
	for _, tc := range []struct {
		frame, file, root string
		same, exact       bool
	}{
		{"/app/src/orders.js", "src/orders.js", "", true, true},
		{"file:///app/src/orders.js", "src/orders.js", "", true, true},
		{"webpack-internal:///./src/orders.ts?a1b2", "web/src/orders.ts", "", true, true},
		{"/app/orders.js", "services/api/orders.js", "services/api", true, true},
		{"/app/index.js", "index.js", "", true, true},
		{"/app/index.js", "other/index.js", "", false, false},
		{"/app/lib/x/index.js", "index.js", "", false, false},
		{"/app/build/orders.js", "src/orders.ts", "", true, false},
		{"/app/orders.py", "src/orders.rb", "", false, false},
		{"/app/src/orders.js", "src/orders.css", "", false, false},
		{"<anonymous>", "src/orders.js", "", false, false},
		{"", "src/orders.js", "", false, false},
	} {
		if same, exact := sameFile(framePath(tc.frame), tc.file, tc.root); same != tc.same || exact != tc.exact {
			t.Errorf("sameFile(%q, %q, root %q) = %v, %v", tc.frame, tc.file, tc.root, same, exact)
		}
	}
}

func TestPatchTouches(t *testing.T) {
	var got []int
	for line := range 20 {
		if patchTouches(ordersPatch, line) {
			got = append(got, line)
		}
	}
	if !slices.Equal(got, []int{10, 11, 12}) { // 10 is next to the removed line
		t.Errorf("touched lines = %v", got)
	}
	if patchTouches("", 1) || patchTouches("@@ broken @@\n+x", 1) {
		t.Error("a patch without a readable hunk touched a line")
	}
}

func TestNamesRoute(t *testing.T) {
	for _, tc := range []struct {
		route, file string
		want        bool
	}{
		{"GET /v1/orders/{id}", "src/orders.js", true},
		{"GET /v1/orders/{id}", "app/api/orders/[id]/route.ts", true},
		{"GET /v1/orders/{id}", "src/OrderController.java", true},
		{"GET /v1/orders/{id}", "src/reorder.js", false},
		{"GET /v1/orders/{id}", "docs/orders.md", false},
		{"GET /v1/orders/{id}", "src/orders.test.js", false},
		{"GET /gift-cards", "src/giftCards.ts", true},
		{"GET /", "src/index.js", false},
		{"GET /__route_other__", "src/route.js", false},
	} {
		if got := namesRoute(tc.file, routeWord(tc.route)); got != tc.want {
			t.Errorf("%s names %s = %v", tc.file, tc.route, got)
		}
	}
}

func TestMainline(t *testing.T) {
	commits := []githubd.ComparedCommit{{SHA: "side1", Parents: []string{"base"}}, {SHA: "direct", Parents: []string{"base"}},
		{SHA: "side2", Parents: []string{"side1"}}, {SHA: "merge", Parents: []string{"direct", "side2"}}}
	var got []string
	for _, c := range Mainline(commits, "merge") {
		got = append(got, c.SHA)
	}
	if !slices.Equal(got, []string{"merge", "direct"}) {
		t.Errorf("mainline = %v", got)
	}
	if Mainline([]githubd.ComparedCommit{{SHA: "a", Parents: []string{"a"}}}, "a") == nil {
		t.Error("a commit that names itself was dropped")
	}
}

func TestWorseRoutes(t *testing.T) {
	baseline := map[string]RouteSample{"GET /a": {Requests: 100, ServerErrors: 10, P95MS: 50}, "GET /slow": {Requests: 100, P95MS: 50}, "GET /quiet": {Requests: 3, P95MS: 50}}
	release := map[string]RouteSample{"GET /a": {Requests: 100, ServerErrors: 11, P95MS: 50}, "GET /slow": {Requests: 100, P95MS: 900}, "GET /quiet": {Requests: 3, P95MS: 900},
		"GET /new": {Requests: 20, ServerErrors: 4}}
	got := WorseRoutes(release, baseline)
	if len(got) != 2 || got[0].Route != "GET /new" || got[0].Kind != api.ReleaseCauseFailingRoute || got[1].Route != "GET /slow" || got[1].BaselineP95MS != 50 {
		t.Errorf("worse routes = %+v", got)
	}
}

func TestErrorFramesStartWhereItBroke(t *testing.T) {
	e := NewError(state.ReleaseCauseIssue{Event: api.IssueEvent{FrameOrder: "oldest-first",
		Frames: []api.IssueFrame{{File: "main.py", InApp: true}, {File: "orders.py", InApp: true}},
		Causes: []api.IssueCause{{Frames: []api.IssueFrame{{File: "outer.py", InApp: true}}}, {Frames: []api.IssueFrame{{File: "db.py", Line: 7, InApp: true}}}}}})
	var got []string
	for _, f := range e.Frames {
		got = append(got, f.File)
	}
	if !slices.Equal(got, []string{"db.py", "outer.py", "orders.py", "main.py"}) || e.Failure.Line != 7 {
		t.Errorf("frames = %v, failure %+v", got, e.Failure)
	}
}
