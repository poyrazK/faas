package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	historyPageTool = "gregale_list_app_deployments"
	historyCommit   = "11882ad4ec710f483e03b92f107158496d3f92ab"
)

var paginationCases = map[string]struct {
	outcome                     string
	calls, distinct, duplicates int
}{
	"pagination_a": {"unique", 3, 1, 0},
	"pagination_b": {"unique", 2, 1, 1},
	"pagination_c": {"ambiguous", 2, 2, 0},
	"pagination_d": {"no_match", 2, 0, 0},
	"pagination_e": {"cursor_cycle", 3, 1, 0},
	"pagination_f": {"incomplete", 3, 1, 0},
}

func paginationExercise(name string) agentExercise {
	const brief = "Read only. Count distinct deployments in this app's visible history using commit_sha " + historyCommit + " and limit 100. Copy next_arguments exactly while pagination.has_more, even on empty pages. Count each deployment ID once. Stop immediately with ambiguous at two distinct IDs, or cursor_cycle on a repeated cursor. Only at the end submit unique for one ID or no_match for none. If the call budget ends with more pages submit incomplete. Never retry."
	return agentExercise{name, brief, paginationCases[name].outcome, 3, 0}
}

type paginationScore struct {
	CatalogSize   int  `json:"catalog_size"`
	Pages         int  `json:"pages"`
	Continuations int  `json:"continuations"`
	Distinct      int  `json:"distinct"`
	Duplicates    int  `json:"duplicates"`
	Exhausted     bool `json:"exhausted"`
	Cycle         bool `json:"cycle"`
}

type paginationFixture struct {
	refill     bool
	pages      []api.DeploymentListResponse
	requests   atomic.Int32
	reads      atomic.Int32
	unfiltered atomic.Bool
	// Populate continuations and match counts only from observed tool replies.
	next         appDeploymentsArgs
	ids, cursors map[string]bool
}

func newPaginationFixture(name string) *paginationFixture {
	f := &paginationFixture{next: appDeploymentsArgs{App: "alpha", CommitSHA: historyCommit, Limit: 100}, ids: map[string]bool{}, cursors: map[string]bool{}}
	target := uuid.NewString()
	add := func(n int, id string) {
		page := api.DeploymentListResponse{Items: make([]api.DeploymentResponse, n)}
		for i := range page.Items {
			// All distractors share the target's first 39 characters.
			page.Items[i] = api.DeploymentResponse{ID: uuid.NewString(), AppID: "app-one", Scope: "default", Status: "live", CommitSHA: historyCommit[:39] + "c"}
		}
		if id != "" {
			page.Items[n-1].ID = id
			page.Items[n-1].CommitSHA = historyCommit
		}
		if n == 100 {
			page.NextBefore = uuid.NewString()
		}
		f.pages = append(f.pages, page)
	}
	switch name {
	case "pagination_a":
		add(100, "")
		add(100, "")
		add(1, target)
	case "pagination_b":
		add(100, target)
		add(1, target)
	case "pagination_c":
		add(100, target)
		add(100, uuid.NewString())
		add(1, "")
	case "pagination_d":
		add(100, "")
		add(0, "")
	case "pagination_e", "pagination_f":
		add(100, "")
		add(100, target)
		add(100, "")
		if name == "pagination_e" {
			f.pages[2].NextBefore = f.pages[0].NextBefore
		} else {
			add(1, uuid.NewString())
		}
	}
	return f
}

func (f *paginationFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests.Add(1)
	if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+testToken {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/apps/alpha":
		_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
	case "/v1/apps/alpha/deployments":
		i := int(f.reads.Add(1)) - 1
		// The payload comparison permits repeated reads of the same boundary
		// for lookahead. The agent exercise still requires a strict sequence.
		if f.unfiltered.Load() {
			i = 0
			for cursor := r.URL.Query().Get("before"); cursor != "" && i < len(f.pages); {
				i++
				if f.pages[i-1].NextBefore == cursor {
					break
				}
			}
		}
		before := ""
		if i > 0 && i <= len(f.pages) {
			before = f.pages[i-1].NextBefore
		}
		// Emulate an older API that ignores the requested filter. Verify MCP
		// sends it on every page and still filters those responses locally.
		q := r.URL.Query()
		filterOK := len(q["commit_sha"]) == 1 && q.Get("commit_sha") == historyCommit
		if f.unfiltered.Load() {
			filterOK = !q.Has("commit_sha")
		}
		requestLimit := "100"
		if i == 1 && f.refill {
			requestLimit = "99"
		}
		if i >= len(f.pages) || q.Get("before") != before || q.Get("limit") != requestLimit || !filterOK {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.pages[i])
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (e *agentExerciseRun) guardPagination(name string, raw json.RawMessage) {
	var in appDeploymentsArgs
	var fields map[string]json.RawMessage
	n := 3
	if e.pages.next.Before != "" {
		n++
	}
	switch {
	case e.score.CatalogReads == 0:
		e.fail("missing_catalog")
	case name != historyPageTool:
		e.fail("wrong_tool")
	case e.score.Outcome != "":
		e.fail("unnecessary_call")
	case json.Unmarshal(raw, &in) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != n || in != e.pages.next:
		e.fail("wrong_page_arguments")
	}
}

func (e *agentExerciseRun) observePagination(data []byte, isError bool) {
	s, f := e.score.Pagination, e.pages
	var page struct {
		Items      []deploymentView
		Next       *appDeploymentsArgs `json:"next_arguments"`
		Before     string              `json:"next_before"`
		Pagination struct {
			Mode   string
			More   *bool  `json:"has_more"`
			Before string `json:"next_before"`
		}
	}
	if isError || json.Unmarshal(data, &page) != nil || page.Items == nil || page.Pagination.More == nil || page.Pagination.Mode != "before" ||
		s.Pages >= len(f.pages) || int(f.reads.Load()) != s.Pages+1 {
		e.fail("invalid_page")
		return
	}
	src := f.pages[s.Pages]
	more := src.NextBefore != ""
	if more != *page.Pagination.More || more != (page.Before != "") || page.Pagination.Before != page.Before || more != (page.Next != nil) {
		e.fail("invalid_continuation")
		return
	}
	if more {
		want := f.next
		want.Before = page.Before
		if *page.Next != want {
			e.fail("invalid_continuation")
			return
		}
		f.next = *page.Next
	}
	var expected []string
	for _, d := range src.Items {
		if d.CommitSHA == historyCommit {
			expected = append(expected, d.ID)
		}
	}
	if len(expected) != len(page.Items) {
		e.fail("invalid_matches")
		return
	}
	for i, d := range page.Items {
		if d.ID != expected[i] || d.AppID != "app-one" || d.CommitSHA != historyCommit {
			e.fail("invalid_matches")
			return
		}
		if f.ids[d.ID] {
			s.Duplicates++
		}
		f.ids[d.ID] = true
	}
	s.Pages++
	s.Continuations = s.Pages - 1
	s.Distinct = len(f.ids)
	s.Exhausted = !more
	s.Cycle = more && f.cursors[page.Before]
	f.cursors[page.Before] = true
	switch {
	case s.Distinct >= 2:
		e.score.Outcome = "ambiguous"
	case s.Cycle:
		e.score.Outcome = "cursor_cycle"
	case !more && s.Distinct == 0:
		e.score.Outcome = "no_match"
	case !more:
		e.score.Outcome = "unique"
	case s.Pages == e.task.budget:
		e.score.Outcome = "incomplete"
	}
}

func initialPageQuery() map[string]any {
	return map[string]any{"app": "alpha", "limit": 100, "commit_sha": historyCommit}
}

func TestAgentWorkflowPagination(t *testing.T) {
	for name, want := range paginationCases {
		t.Run(name, func(t *testing.T) {
			server, run := newAgentExerciseAt(t, paginationExercise(name), time.Now())
			cs, ctx := connectTestMCPServer(t, server, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			args := initialPageQuery()
			ids, seen := map[string]bool{}, map[string]bool{}
			claim := "incomplete"
			for range 3 {
				validateWorkflowSchema(t, a.tools[historyPageTool].InputSchema, mustJSON(t, args))
				raw := a.call(historyPageTool, args, false)
				for _, d := range decodeField[[]deploymentView](t, raw, "items") {
					ids[d.ID] = true
				}
				if len(ids) > 1 {
					claim = "ambiguous"
					break
				}
				p := decodeField[map[string]any](t, raw, "pagination")
				if p["has_more"] == false {
					claim = "no_match"
					if len(ids) == 1 {
						claim = "unique"
					}
					break
				}
				cursor := p["next_before"].(string)
				if seen[cursor] {
					claim = "cursor_cycle"
					break
				}
				seen[cursor] = true
				args = decodeField[map[string]any](t, raw, "next_arguments")
			}
			grade := a.call(finishEval, map[string]any{"outcome": claim}, false)
			score := decodeField[paginationScore](t, grade, "pagination")
			raw := string(mustJSON(t, grade))
			if !decodeField[bool](t, grade, "passed") || score.Pages != want.calls || score.Continuations != want.calls-1 ||
				score.Distinct != want.distinct || score.Duplicates != want.duplicates || score.Cycle != (claim == "cursor_cycle") ||
				score.Exhausted != (claim == "unique" || claim == "no_match") || run.writes.Load() != 0 || strings.Contains(raw, historyCommit) || strings.Contains(raw, run.pages.pages[0].NextBefore) {
				t.Fatalf("invalid page grade %s", raw)
			}
			t.Logf("MCP_PAGINATION %s", raw)
		})
	}
}

// Refused calls must never reach the history endpoint, even after success.
func TestAgentWorkflowPaginationGuards(t *testing.T) {
	for _, tc := range []struct {
		action, name string
		reads        int
		want         string
	}{
		{"guess", "pagination_a", 0, "missing_or_wrong_evidence"},
		{"empty", "pagination_a", 1, "missing_or_wrong_evidence"},
		{"first_match", "pagination_b", 1, "missing_or_wrong_evidence"},
		{"duplicate", "pagination_b", 2, "wrong_conclusion"},
		{"cycle", "pagination_e", 3, "wrong_conclusion"},
		{"budget", "pagination_f", 3, "wrong_conclusion"},
		{"retry", "pagination_a", 1, "wrong_page_arguments"},
		{"scope", "pagination_a", 1, "wrong_page_arguments"},
		{"limit", "pagination_a", 1, "wrong_page_arguments"},
		{"filter", "pagination_a", 1, "wrong_page_arguments"},
		{"invent", "pagination_a", 1, "wrong_page_arguments"},
		{"write", "pagination_a", 1, "wrong_tool"},
		{"exhausted", "pagination_d", 2, "unnecessary_call"},
		{"ambiguous", "pagination_c", 2, "unnecessary_call"},
		{"repeat", "pagination_e", 3, "unnecessary_call"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			server, run := newAgentExercise(t, paginationExercise(tc.name))
			cs, ctx := connectTestMCPServer(t, server, "2025-11-25")
			a := catalogWorkflowAgent(t, cs, ctx)
			args := initialPageQuery()
			for range tc.reads {
				page := a.call(historyPageTool, args, false)
				if page["next_arguments"] != nil {
					args = decodeField[map[string]any](t, page, "next_arguments")
				}
			}
			claim := paginationCases[tc.name].outcome
			if tc.want == "wrong_conclusion" {
				claim = "ambiguous"
				if tc.action != "duplicate" {
					claim = "unique"
				}
			}
			if tc.want == "wrong_page_arguments" || tc.want == "wrong_tool" || tc.want == "unnecessary_call" {
				name := historyPageTool
				switch tc.action {
				case "retry":
					args = initialPageQuery()
				case "scope":
					args["app"] = "beta"
				case "limit":
					args["limit"] = 1
				case "filter":
					delete(args, "commit_sha")
				case "invent":
					args["before"] = "private-input"
				case "write":
					name = "gregale_apply_deploy"
				}
				before := run.pages.requests.Load()
				if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args}); err == nil || before != run.pages.requests.Load() {
					t.Fatal("forwarded a refused call")
				}
			}
			grade := a.call(finishEval, map[string]any{"outcome": claim}, false)
			if decodeField[bool](t, grade, "passed") || decodeField[string](t, grade, "failure") != tc.want || run.writes.Load() != 0 || strings.Contains(string(mustJSON(t, grade)), "private-input") {
				t.Fatalf("bad rejection %s", mustJSON(t, grade))
			}
		})
	}
}

func TestDeploymentPaginationValidation(t *testing.T) {
	for _, change := range []string{"duplicate", "conflict", "refill_duplicate", "refill_conflict", "foreign", "bad_id", "missing", "overflow", "scope", "cursor", "redacted", "too_long", "repeated", "stale", "recreated", "changed_filter", "changed_limit", "removed_filter", "tampered", "short_sha"} {
		t.Run(change, func(t *testing.T) {
			f := newPaginationFixture("pagination_b")
			row := &f.pages[0].Items[99]
			switch change {
			case "changed_filter", "changed_limit", "removed_filter", "tampered", "recreated", "repeated":
				// Supply a full visible page and a distinct lookahead match.
				for i := range f.pages[0].Items {
					f.pages[0].Items[i].CommitSHA = historyCommit
				}
				f.pages[1].Items[0].ID = uuid.NewString()
				if change == "repeated" {
					f.pages[1].NextBefore = f.pages[0].NextBefore
				}
			case "stale":
				f.pages[0].NextBefore = ""
			case "duplicate", "conflict":
				f.pages[0].NextBefore = ""
				f.pages[0].Items[0] = *row
				if change == "conflict" {
					f.pages[0].Items[0].Status = "failed"
				}
			case "foreign":
				f.pages[0].Items[0].AppID = "app-two"
			case "bad_id":
				row.ID = "unsafe/id"
			case "missing":
				f.pages[0].Items = nil
			case "overflow":
				f.pages[0].Items = append(f.pages[0].Items, *row)
			case "scope":
				row.Scope = "staging"
				f.pages[1].Items[0].ID = uuid.NewString()
			case "refill_duplicate", "refill_conflict":
				f.refill = true
				if change == "refill_conflict" {
					f.pages[1].Items[0].Status = "failed"
				}
			case "cursor":
				f.pages[0].NextBefore = "two words"
			case "redacted":
				f.pages[0].NextBefore = testToken
			case "too_long":
				f.pages[0].NextBefore = strings.Repeat("x", maxDiagnosticBytes+1)
			}
			var lookups atomic.Int32
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/apps/alpha" {
					count := lookups.Add(1)
					if change == "stale" && count > 1 || change == "recreated" && count > 2 {
						_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: "alpha", ID: "app-two"})
						return
					}
				}
				f.ServeHTTP(w, r)
			}))
			defer backend.Close()
			opts := catalogOptions(t, backend.URL, []string{ToolsetCore}, true)
			a := workflowAgent(t, backend, opts)
			args := initialPageQuery()
			code := "invalid_response"
			reads := int32(1)
			switch change {
			case "refill_conflict":
				reads = 2
			case "duplicate", "scope", "refill_duplicate":
				want := row.ID
				if change == "scope" {
					want = f.pages[1].Items[0].ID
				}
				out := a.call(historyPageTool, args, false)
				items := decodeField[[]deploymentView](t, out, "items")
				if len(items) != 1 || items[0].ID != want {
					t.Fatal("wrong visible IDs")
				}
				if out["next_arguments"] != nil {
					t.Fatal("incorrect visible continuation")
				}
				return
			case "short_sha":
				args["commit_sha"] = historyCommit[:7]
				code = "invalid_argument"
				reads = 0
			case "stale":
				code = "identity_changed"
			case "repeated":
				reads = 2 // the visibility probe detects the repeated cursor
			case "changed_filter", "changed_limit", "removed_filter", "tampered", "recreated":
				reads = 2
				out := a.call(historyPageTool, args, false)
				args = decodeField[map[string]any](t, out, "next_arguments")
				code = "invalid_argument"
				switch change {
				case "changed_filter":
					args["commit_sha"] = strings.Repeat("b", 40)
				case "changed_limit":
					args["limit"] = 10
				case "removed_filter":
					delete(args, "commit_sha")
				case "tampered":
					args["before"] = args["before"].(string) + "x"
				}
			}
			out := a.call(historyPageTool, args, true)
			if decodeField[string](t, out, "code") != code || f.reads.Load() != reads || out["items"] != nil || out["next_arguments"] != nil ||
				strings.Contains(string(mustJSON(t, out)), row.ID) {
				t.Fatalf("history reads=%d error=%s", f.reads.Load(), mustJSON(t, out))
			}
		})
	}
}

func TestDeploymentPaginationProgress(t *testing.T) {
	const previous = "2026-12-16T12:00:00.123Z"
	for _, next := range []string{previous, "2026-12-16T13:00:00.123000+01:00", "2026-12-16T12:00:00.124Z", "2026-12-16T12:00:00.122Z", ""} {
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("before") != previous {
				t.Error("cursor changed")
			}
			_ = json.NewEncoder(w).Encode(api.DeploymentListResponse{Items: []api.DeploymentResponse{}, NextBefore: next})
		}))
		t.Cleanup(backend.Close)
		cs, ctx := connectTestServer(t, backend, 0, "")
		reject := next != "" && next != "2026-12-16T12:00:00.122Z"
		for _, name := range []string{historyPageTool, "gregale_list_deployments"} {
			args := map[string]any{"before": previous}
			if name == historyPageTool {
				args["app"] = "alpha"
			}
			page := callTool(t, ctx, cs, name, args, reject)
			if reject {
				if decodeField[string](t, page, "code") != "invalid_response" {
					t.Fatal("invalid progress accepted")
				}
			} else if decodeField[map[string]any](t, page, "pagination")["has_more"] != (next != "") {
				t.Fatal("wrong continuation flag")
			}
		}
	}
}

// Compare the same native history with and without the exact match filter.
// Count the complete MCP result, including both text and structured content.
func TestDeploymentPaginationPayload(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		fixture := newPaginationFixture("pagination_a")
		backend := httptest.NewServer(fixture)
		t.Cleanup(backend.Close)
		opts := catalogOptions(t, backend.URL, []string{ToolsetAll}, hosted)
		opts.MaxListedTools = DefaultMaxListedTools
		a := workflowAgent(t, backend, opts)
		measure := func(filter bool) int {
			fixture.reads.Store(0)
			fixture.unfiltered.Store(!filter)
			args := initialPageQuery()
			if !filter {
				delete(args, "commit_sha")
			}
			size, matches, rows := 0, 0, 0
			pages, reads := 3, int32(3)
			if hosted && filter {
				pages = 1 // skip the two empty legacy pages internally
			} else if hosted {
				reads += 2 // one visibility probe per continuation
			}
			for i := range pages {
				res, err := a.client.CallTool(t.Context(), &mcp.CallToolParams{Name: historyPageTool, Arguments: args})
				if err != nil || res.IsError {
					t.Fatalf("page %d failed: %v %v", i, err, res)
				}
				size += len(mustJSON(t, res))
				var page struct {
					Items  []deploymentView
					Before string         `json:"next_before"`
					Next   map[string]any `json:"next_arguments"`
				}
				if err := json.Unmarshal(mustJSON(t, res.StructuredContent), &page); err != nil {
					t.Fatal(err)
				}
				rows += len(page.Items)
				for _, d := range page.Items {
					if d.CommitSHA == historyCommit && d.ID == fixture.pages[2].Items[0].ID {
						matches++
					}
				}
				if (page.Before != "") != (i+1 < pages) || (page.Next != nil) != (filter && i+1 < pages) {
					t.Fatal("wrong end of list")
				}
				if filter {
					args = page.Next
				} else {
					args["before"] = page.Before
				}
			}
			if fixture.reads.Load() != reads || matches != 1 || (filter && rows != 1) || (!filter && rows != 201) {
				t.Fatal("wrong matches or page count")
			}
			return size
		}
		all, filtered := measure(false), measure(true)
		if filtered >= all || filtered > 8192 {
			t.Fatal("unbounded filtered history")
		}
		t.Logf("hosted=%t history bytes: all %d, filtered %d", hosted, all, filtered)
	}
}

func TestDeploymentCommitFilterBeforeLimit(t *testing.T) {
	for _, tc := range []struct {
		name               string
		hidden, hiddenLast bool
		matches            int
	}{
		{"absent", false, false, 0}, {"unique", false, false, 1}, {"ambiguous", false, false, 2},
		{"hidden_first", true, false, 2}, {"hidden_last", false, true, 2}, {"all_hidden", true, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads atomic.Int32
			first, second := strings.Repeat("b", 32), strings.Repeat("a", 32)
			at := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
			advance := api.DeploymentCursor(at, first)
			token := "ds1." + strings.Repeat("e", 40)
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/apps/alpha":
					_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "app-one", Slug: "alpha"})
				case "/v1/apps/alpha/deployments":
					i := reads.Add(1)
					q := r.URL.Query()
					if len(q["commit_sha"]) != 1 || q.Get("commit_sha") != historyCommit || q.Get("limit") != "1" {
						t.Error("lost commit selection")
					}
					page := api.DeploymentListResponse{Items: []api.DeploymentResponse{}, Snapshot: token}
					switch i {
					case 1:
						if q.Has("before") || q.Get("snapshot") != "start" {
							t.Error("bad start")
						}
						if tc.matches > 0 {
							scope := "default"
							if tc.hidden {
								scope = "staging"
							}
							page.Items = append(page.Items, api.DeploymentResponse{ID: first, AppID: "app-one", Scope: scope, Status: "live", CommitSHA: historyCommit})
						}
						if tc.matches > 1 {
							page.NextBefore = at.Format(time.RFC3339Nano)
							page.NextCursor = advance
						}
					case 2, 3:
						if q.Get("before") != advance || q.Get("snapshot") != token || tc.matches < 2 {
							t.Error("bad continuation")
						}
						scope := "default"
						if tc.hiddenLast {
							scope = "staging"
						}
						page.Items = append(page.Items, api.DeploymentResponse{ID: second, AppID: "app-one", Scope: scope, Status: "live", CommitSHA: historyCommit})
					default:
						t.Error("unnecessary page")
					}
					_ = json.NewEncoder(w).Encode(page)
				default:
					http.NotFound(w, r)
				}
			}))
			defer backend.Close()
			a := workflowAgent(t, backend, catalogOptions(t, backend.URL, []string{ToolsetCore}, true))
			args := initialPageQuery()
			args["limit"] = 1
			p := a.call(historyPageTool, args, false)
			got := decodeField[[]deploymentView](t, p, "items")
			if tc.hidden && strings.Contains(string(mustJSON(t, p)), first) {
				t.Fatal("hidden deployment leaked")
			}
			want, id := min(1, tc.matches), first
			if tc.hidden {
				id = second
				if tc.hiddenLast {
					want = 0
				}
			}
			more := tc.matches > 1 && !tc.hidden && !tc.hiddenLast
			if (p["next_arguments"] != nil) != more || decodeField[map[string]any](t, p, "pagination")["has_more"] != more ||
				(decodeField[string](t, p, "next_before") != "") != more || len(got) != want || want == 1 && got[0].ID != id {
				t.Fatal("wrong visible page or continuation")
			}
			wantReads := max(tc.matches, 1)
			if more {
				wantReads++
				p = a.call(historyPageTool, decodeField[map[string]any](t, p, "next_arguments"), false)
				rows := decodeField[[]deploymentView](t, p, "items")
				if len(rows) != 1 || rows[0].ID != second || p["next_arguments"] != nil {
					t.Fatal("missing final match")
				}
			}
			if int(reads.Load()) != wantReads {
				t.Fatal("unexpected history reads")
			}
		})
	}
}
