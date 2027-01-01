package agents_test

// adr: 20261228150000

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/agenttrace/intake"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	trace1 = "4bf92f3577b34da6a3ce929d0e0e4731"
	trace2 = "4bf92f3577b34da6a3ce929d0e0e4732"
	trace3 = "4bf92f3577b34da6a3ce929d0e0e4733"
)

var ampleTraceLimits = agents.ExternalTraceLimits{Spans: 1000, ContentBytes: 1000}

func outsideSpan(trace string, id int, parent string, at time.Time, change func(*intake.Span)) intake.Span {
	s := intake.Span{TraceID: trace, ID: fmt.Sprintf("%016x", id), ParentID: parent, Name: "step", Kind: intake.KindStep, Service: "shop", Start: at, End: at.Add(time.Second)}
	if change != nil {
		change(&s)
	}
	return s
}

func TestExternalTraces(t *testing.T) {
	_, s := deployFixture(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	root := fmt.Sprintf("%016x", 1)
	add := func(limits agents.ExternalTraceLimits, spans ...intake.Span) agents.ExternalTraceResult {
		t.Helper()
		res, err := s.AddExternalSpans(ctx, account, spans, limits)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	// The children arrive first, as exporters send them.
	children := []intake.Span{
		outsideSpan(trace1, 2, root, at.Add(time.Second), func(s *intake.Span) {
			s.Kind, s.Model, s.InputTokens, s.OutputTokens = intake.KindModel, "claude", 10, 5
			s.Input, s.Conversation = agentcontent.Part{Text: "hello"}, "c1"
		}),
		outsideSpan(trace1, 3, root, at.Add(2*time.Second), func(s *intake.Span) {
			s.Kind, s.Tool, s.Failed, s.ErrorType = intake.KindTool, "search", true, "Timeout"
		}),
	}
	if res := add(ampleTraceLimits, children...); res.Stored != 2 || res.MonthSpans != 2 {
		t.Fatalf("first export %+v", res)
	}
	got, spans, err := s.ExternalTrace(ctx, account, trace1)
	if err != nil || got.Agent != "shop" || got.Failed || got.Errors != 1 || len(spans) != 2 || spans[0].HasContent {
		t.Fatalf("trace %+v %+v, %v", got, spans, err)
	}
	// An export sent twice, once with the root, counts once.
	rootSpan := outsideSpan(trace1, 1, "", at, func(s *intake.Span) {
		s.Kind, s.Agent, s.Name, s.End = intake.KindAgent, "triage", "invoke triage", at.Add(5*time.Second)
	})
	if res := add(ampleTraceLimits, append(children, rootSpan, rootSpan)...); res.Stored != 1 || res.MonthSpans != 3 {
		t.Fatalf("second export %+v", res)
	}
	got, spans, err = s.ExternalTrace(ctx, account, trace1)
	want := agents.ExternalTrace{ID: trace1, Agent: "triage", Name: "invoke triage", Conversation: "c1", StartedAt: at, EndedAt: at.Add(5 * time.Second), Spans: 3, ModelCalls: 1, ToolCalls: 1,
		Errors: 1, InputTokens: 10, OutputTokens: 5, UnpricedCalls: 1}
	got.StartedAt, got.EndedAt = got.StartedAt.UTC(), got.EndedAt.UTC()
	if err != nil || got != want {
		t.Fatalf("trace %+v\nwant  %+v, %v", got, want, err)
	}
	if len(spans) != 3 || spans[0].ID != root || spans[2].Tool != "search" || spans[2].ErrorType != "Timeout" || spans[1].InputTokens != 10 {
		t.Errorf("spans %+v", spans)
	}

	// Past the quota a new trace is refused, and one already begun is finished
	// with at most a tenth of the quota.
	const quota = 100 / api.AgentTraceFinishPercent
	var fill []intake.Span
	for i := range quota - 3 {
		fill = append(fill, outsideSpan(trace1, 100+i, root, at, nil))
	}
	tight := agents.ExternalTraceLimits{Spans: quota}
	if res := add(tight, fill...); res.OverQuota != 0 || res.MonthSpans != quota {
		t.Fatalf("up to the quota %+v", res)
	}
	res := add(tight, outsideSpan(trace2, 1, "", at, nil), outsideSpan(trace1, 4, root, at, nil))
	if res.Stored != 1 || res.OverQuota != 1 || res.MonthSpans != quota+1 {
		t.Fatalf("past the quota %+v", res)
	}
	if res := add(tight, outsideSpan(trace1, 5, root, at, nil)); res.Stored != 0 || res.OverQuota != 1 {
		t.Fatalf("a begun trace grows without end: %+v", res)
	}
	if _, _, err := s.ExternalTrace(ctx, account, trace2); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("a refused trace is there: %v", err)
	}
	if a, err := s.ExternalTraceAccount(ctx, account); err != nil || a.Spans != quota+1 || a.RefusedSpans != 2 || a.RecordContent {
		t.Errorf("account %+v, %v", a, err)
	}

	add(ampleTraceLimits, outsideSpan(trace2, 1, "", at, func(s *intake.Span) { s.Failed = true }))
	failed := true
	for name, tc := range map[string]struct {
		account string
		f       agents.ExternalTraceFilter
		want    []string
	}{
		"all":             {account, agents.ExternalTraceFilter{}, []string{trace2, trace1}},
		"by agent":        {account, agents.ExternalTraceFilter{Agent: "triage"}, []string{trace1}},
		"by service":      {account, agents.ExternalTraceFilter{Agent: "shop"}, []string{trace2}},
		"by conversation": {account, agents.ExternalTraceFilter{Conversation: "c1"}, []string{trace1}},
		"failed":          {account, agents.ExternalTraceFilter{Failed: &failed}, []string{trace2}},
		"next page":       {account, agents.ExternalTraceFilter{Before: trace2}, []string{trace1}},
		"other account":   {other, agents.ExternalTraceFilter{}, nil},
	} {
		tc.f.Limit = 10
		list, err := s.ExternalTraces(ctx, tc.account, tc.f)
		var ids []string
		for _, one := range list {
			ids = append(ids, one.ID)
		}
		if err != nil || fmt.Sprint(ids) != fmt.Sprint(tc.want) {
			t.Errorf("%s: %v, %v, want %v", name, ids, err, tc.want)
		}
	}

	stats, err := s.ExternalTraceStats(ctx, account, "", at.Add(-time.Hour))
	if err != nil || len(stats) != 2 || stats[0].Agent != "shop" || stats[0].Failed != 1 || stats[1].Agent != "triage" || stats[1].InputTokens != 10 || stats[1].P50MS != 5000 {
		t.Errorf("stats %+v, %v", stats, err)
	}

	if err := s.DeleteExternalTrace(ctx, other, trace1); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account deleted the trace: %v", err)
	}
	if err := s.DeleteExternalTrace(ctx, account, trace1); err != nil {
		t.Error(err)
	}
	if _, _, err := s.ExternalTrace(ctx, account, trace1); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("a deleted trace is there: %v", err)
	}
}

func TestExternalTraceHoldsBoundedSpans(t *testing.T) {
	_, s := deployFixture(t)
	at := time.Now().UTC()
	var spans []intake.Span
	for i := range api.AgentTraceSpansMax + 2 {
		spans = append(spans, outsideSpan(trace1, i+1, "", at, nil))
	}
	res, err := s.AddExternalSpans(context.Background(), account, spans, agents.ExternalTraceLimits{Spans: 1 << 20})
	if err != nil || res.Stored != api.AgentTraceSpansMax || res.OverTrace != 2 {
		t.Errorf("%+v, %v", res, err)
	}
}

// Text is stored only while the account records it and the month has room,
// goes after 7 days, and the trace after the plan's retention.
func TestExternalTraceContent(t *testing.T) {
	pool, s := deployFixture(t)
	ctx := context.Background()
	at := time.Now().UTC()
	text := func(trace string, in string) intake.Span {
		return outsideSpan(trace, 1, "", at, func(s *intake.Span) { s.Input, s.Error = agentcontent.Part{Text: in, Truncated: true}, "e" })
	}
	id := fmt.Sprintf("%016x", 1)
	if err := s.SetExternalTraceContent(ctx, account, true); err != nil {
		t.Fatal(err)
	}
	limits := agents.ExternalTraceLimits{Spans: 100, ContentBytes: 8}
	res, err := s.AddExternalSpans(ctx, account, []intake.Span{text(trace1, "hello"), text(trace2, "again")}, limits)
	if err != nil || res.Stored != 2 || !res.ContentFull {
		t.Fatalf("%+v, %v", res, err)
	}
	if c, err := s.ExternalSpanContent(ctx, account, trace1, id); err != nil || c.Input != "hello" || !c.InputTruncated || c.Error != "e" {
		t.Errorf("content %+v, %v", c, err)
	}
	if _, err := s.ExternalSpanContent(ctx, account, trace2, id); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("content past the bound: %v", err)
	}
	if _, err := s.ExternalSpanContent(ctx, other, trace1, id); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account read the content: %v", err)
	}
	if a, err := s.ExternalTraceAccount(ctx, account); err != nil || !a.RecordContent || a.ContentBytes != 6 {
		t.Errorf("account %+v, %v", a, err)
	}
	if err := s.SetExternalTraceContent(ctx, account, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddExternalSpans(ctx, account, []intake.Span{text(trace3, "x")}, ampleTraceLimits); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ExternalSpanContent(ctx, account, trace3, id); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("content was kept while recording is off: %v", err)
	}

	for _, q := range []string{`UPDATE agent_trace_span_contents SET created_at=now()-interval '8 days'`,
		`UPDATE agent_traces SET created_at=now()-interval '400 days' WHERE trace_id='` + intake.UUID(trace2) + `'`,
		`UPDATE agent_trace_accounts SET usage_month='2020-01-01'`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.PruneTimelines(ctx); err != nil {
		t.Fatal(err)
	}
	var traces, contents int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM agent_traces), (SELECT count(*) FROM agent_trace_span_contents)`).Scan(&traces, &contents); err != nil || traces != 2 || contents != 0 {
		t.Errorf("%d traces and %d contents are left, %v", traces, contents, err)
	}
	// A new month starts from zero.
	if a, err := s.ExternalTraceAccount(ctx, account); err != nil || a.Spans != 0 || a.ContentBytes != 0 {
		t.Errorf("account in a new month %+v, %v", a, err)
	}
	if res, err := s.AddExternalSpans(ctx, account, []intake.Span{text(trace2, "x")}, ampleTraceLimits); err != nil || res.MonthSpans != 1 {
		t.Errorf("first export of a month %+v, %v", res, err)
	}
}
