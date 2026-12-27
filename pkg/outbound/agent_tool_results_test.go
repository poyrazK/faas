package outbound

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
)

type textTool struct {
	fakeTool
	text    string
	isError bool
}

func (t *textTool) Call(context.Context, AgentRunIdentity, json.RawMessage) (string, bool, error) {
	return t.text, t.isError, nil
}

func newTestResults(t *testing.T) *AgentToolResults {
	t.Helper()
	s, err := NewAgentToolResults(prometheus.NewRegistry())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func resultID(t *testing.T, shown string) string {
	t.Helper()
	m := regexp.MustCompile(`with id "([^"]+)"`).FindStringSubmatch(shown)
	if m == nil {
		t.Fatalf("no id in %q", shown[:min(len(shown), 300)])
	}
	return m[1]
}

func readResult(t *testing.T, cs *mcp.ClientSession, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: api.AgentCapabilityReadResult, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

func TestLargeToolResultIsShortenedAndReadBack(t *testing.T) {
	var long strings.Builder
	for i := range 9000 {
		fmt.Fprintf(&long, "%d é;", i)
	}
	tool := &textTool{fakeTool: fakeTool{name: api.AgentCapabilityWebFetch, enabled: true}, text: long.String()}
	store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Plan: api.PlanPro, Policy: allow(tool.name)}}
	srv, gateway := serveCapabilityGateway(t, store, tool)
	gateway.Results = newTestResults(t)
	cs := connect(t, srv)

	if names := listed(t, cs); !slices.Contains(names, api.AgentCapabilityReadResult) {
		t.Fatalf("listed %v, without %s", names, api.AgentCapabilityReadResult)
	}
	shown, isError := callText(t, cs, tool.name)
	if isError || len(shown) > api.AgentToolResultInlineMaxBytes || !strings.Contains(shown, "0 é;1 é;") || !strings.HasSuffix(shown, "8999 é;") {
		t.Fatalf("shown %d bytes, error %v", len(shown), isError)
	}
	id := resultID(t, shown)

	// Reading on from each answer's offset gives back the whole result.
	var got strings.Builder
	next := regexp.MustCompile(`Continue with offset (\d+)\.\]`)
	for offset := 0; ; {
		part, isError := readResult(t, cs, map[string]any{"id": id, "offset": offset})
		header, body, _ := strings.Cut(part, "\n")
		if isError || !utf8.ValidString(body) || len(body) > api.AgentToolResultReadMaxBytes {
			t.Fatalf("part at %d: %d bytes, error %v", offset, len(body), isError)
		}
		got.WriteString(body)
		m := next.FindStringSubmatch(header)
		if m == nil {
			break
		}
		if _, err := fmt.Sscan(m[1], &offset); err != nil {
			t.Fatal(err)
		}
	}
	if got.String() != tool.text {
		t.Fatalf("read back %d bytes, want %d", got.Len(), len(tool.text))
	}
	if match, _ := readResult(t, cs, map[string]any{"id": id, "query": "4321 É"}); !strings.Contains(match, "4320 é;4321 é;4322") ||
		!strings.Contains(match, "no more") {
		t.Fatalf("match = %q", match)
	}
	if store.calls != 1 {
		t.Fatalf("%d calls counted against the budget, want only the tool's", store.calls)
	}
}

func TestToolResultsLeftWhole(t *testing.T) {
	big := strings.Repeat("x", api.AgentToolResultInlineMaxBytes+1)
	tests := []struct {
		name, tool, text string
		results          bool
		reader           bool
	}{
		{"switched off", api.AgentCapabilityWebFetch, big, false, false},
		{"at the limit", api.AgentCapabilityWebFetch, big[1:], true, true},
		{"browser state", api.AgentCapabilityBrowser, big, true, false},
		{"desktop state", api.AgentCapabilityDesktop, big, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tool := &textTool{fakeTool: fakeTool{name: tc.tool, enabled: true}, text: tc.text}
			store := &fakeCapabilityStore{running: true, caps: AgentRunCapabilities{Plan: api.PlanPro, Policy: allow(tc.tool)}}
			srv, gateway := serveCapabilityGateway(t, store, tool)
			if tc.results {
				gateway.Results = newTestResults(t)
			}
			cs := connect(t, srv)
			if text, _ := callText(t, cs, tc.tool); text != tc.text {
				t.Fatalf("shown %d bytes, want all %d", len(text), len(tc.text))
			}
			if got := slices.Contains(listed(t, cs), api.AgentCapabilityReadResult); got != tc.reader {
				t.Fatalf("reader listed = %v, want %v", got, tc.reader)
			}
		})
	}
}

func TestKeptResultsBelongToTheirRunAndExpire(t *testing.T) {
	s := newTestResults(t)
	now := time.Unix(1_800_000_000, 0)
	s.now = func() time.Time { return now }
	owner := AgentRunIdentity{AccountID: "a", RunID: "r1"}
	id := s.keep(owner, "secret")
	for _, other := range []AgentRunIdentity{{AccountID: "a", RunID: "r2"}, {AccountID: "b", RunID: "r1"}} {
		if text, refusal := s.read(other, id); text != "" || refusal == "" {
			t.Fatalf("%+v read %q", other, text)
		}
	}
	for range api.AgentToolResultReadsMax {
		if text, refusal := s.read(owner, id); text != "secret" || refusal != "" {
			t.Fatalf("owner read %q, %q", text, refusal)
		}
	}
	if _, refusal := s.read(owner, id); !strings.Contains(refusal, "AgentToolResultReadsMax") {
		t.Fatalf("read past the limit: %q", refusal)
	}
	id = s.keep(owner, "again")
	now = now.Add(time.Duration(api.AgentToolResultKeepSec) * time.Second)
	if text, _ := s.read(owner, id); text != "" {
		t.Fatal("an expired result was read")
	}
	s.keep(owner, "new")
	if len(s.kept) != 1 {
		t.Fatalf("%d results held, want expired ones dropped", len(s.kept))
	}
}

func TestKeptResultsStayWithinTheirLimits(t *testing.T) {
	s := newTestResults(t)
	big := strings.Repeat("x", 1<<20)
	quiet := AgentRunIdentity{AccountID: "quiet", RunID: "q"}
	first := s.keep(quiet, big)
	held := func() (total int, by map[string]int) {
		by = map[string]int{}
		for _, r := range s.kept {
			total += len(r.text)
			by[r.accountID] += len(r.text)
		}
		return total, by
	}
	var last string
	for range 100 {
		last = s.keep(AgentRunIdentity{AccountID: "noisy", RunID: "n"}, big)
	}
	if _, by := held(); by["noisy"] != api.AgentToolResultsAccountMaxBytes {
		t.Fatalf("one account holds %d bytes", by["noisy"])
	}
	if _, refusal := s.read(quiet, first); refusal != "" {
		t.Fatal("one account pushed out another's result below the shared limit")
	}
	if _, refusal := s.read(AgentRunIdentity{AccountID: "noisy", RunID: "n"}, last); refusal != "" {
		t.Fatal("the newest result was dropped")
	}
	for i := range 200 {
		s.keep(AgentRunIdentity{AccountID: fmt.Sprint(i % 20), RunID: "r"}, big)
		if total, _ := held(); total > api.AgentToolResultsMaxBytes {
			t.Fatalf("%d bytes held", total)
		}
	}
}

func TestResultPartsAndMatchesAtTheEdges(t *testing.T) {
	if got := resultPart("héllo", 2, 1); !strings.HasSuffix(got, "\né") {
		t.Fatalf("a limit under one character = %q", got)
	}
	if got := resultPart("abc", 3, 0); !strings.Contains(got, "ends at byte 3") {
		t.Fatalf("past the end = %q", got)
	}
	if got := resultPart("abc", 1, int(^uint(0)>>1)); !strings.HasSuffix(got, "\nbc") {
		t.Fatalf("a huge limit = %q", got)
	}
	if got := resultMatches("a.c abc", "a.c", 1); !strings.Contains(got, "Nothing") {
		t.Fatalf("a query matched as a pattern: %q", got)
	}
	many := strings.Repeat("hit ", api.AgentToolResultMatchesMax+5)
	got := resultMatches(many, "hit", 0)
	if strings.Count(got, "[At byte") != api.AgentToolResultMatchesMax || !strings.Contains(got, "There are more") {
		t.Fatalf("matches = %q", got)
	}
}
