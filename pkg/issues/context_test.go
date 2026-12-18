package issues

import (
	"encoding/json"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestReportedContextDoesNotChangeGrouping(t *testing.T) {
	now := time.Now().UTC()
	base := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", Message: "failed", Frames: []api.IssueFrame{{File: "worker.go", Function: "run", InApp: true}}}
	_, want, _, err := Normalize(base, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	base.Tags = map[string]string{"component": "worker", "email": "private@example.com"}
	base.Breadcrumbs = []api.IssueBreadcrumb{{OccurredAt: now.Add(-2 * time.Hour), Category: "custom", Level: "info", Message: "stale"}, {OccurredAt: now, Category: "workflow", Level: "info", Message: strings.Repeat("x", 300)}}
	got, fp, _, err := Normalize(base, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	if fp != want || len(got.Tags) != 1 || got.Tags["component"] != "worker" || len(got.Breadcrumbs) != 1 || len(got.Breadcrumbs[0].Message) != 256 || got.BreadcrumbsDropped != 1 {
		t.Fatalf("unexpected context: %+v", got)
	}
	found := false
	for _, marker := range got.Redactions {
		if marker == "issue_tag_allowlist" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing allowlist redaction marker")
	}
}

func TestBreadcrumbSkewUsesReportedOccurrence(t *testing.T) {
	now := time.Now().UTC()
	event := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now.Add(4 * time.Minute), ExceptionType: "Error", Breadcrumbs: []api.IssueBreadcrumb{{OccurredAt: now.Add(6 * time.Minute), Category: "custom", Level: "info", Message: "entry"}}}
	got, _, _, err := Normalize(event, now, api.PlanPro.IssueLimits())
	if err != nil || !got.OccurredAt.Equal(now) || len(got.Breadcrumbs) != 1 {
		t.Fatalf("valid skew rejected: %+v %v", got, err)
	}
	event.Breadcrumbs[0].OccurredAt = event.OccurredAt.Add(api.IssueMaxClockSkew + time.Second)
	got, _, _, err = Normalize(event, now, api.PlanPro.IssueLimits())
	if err != nil || len(got.Breadcrumbs) != 0 || got.BreadcrumbsDropped != 1 {
		t.Fatalf("future breadcrumb not dropped and counted: %+v %v", got, err)
	}
}

// Context is supporting evidence: malformed or excess breadcrumbs, tags and
// causes are normalized, trimmed and counted, never a reason to lose the
// failure (Issues hunt r141).
func TestReportedContextNormalizesInsteadOfRejecting(t *testing.T) {
	now := time.Now().UTC()
	for _, c := range []struct {
		crumb           api.IssueBreadcrumb
		category, level string
		kept            bool
	}{
		{api.IssueBreadcrumb{OccurredAt: now, Category: "headers", Level: "info"}, "custom", "info", true},
		{api.IssueBreadcrumb{OccurredAt: now, Category: "navigation", Level: "warn"}, "custom", "warning", true},
		{api.IssueBreadcrumb{OccurredAt: now, Category: "fetch", Level: "fatal"}, "http", "error", true},
		{api.IssueBreadcrumb{OccurredAt: now, Category: "custom", Level: "TRACE"}, "custom", "debug", true},
		{api.IssueBreadcrumb{OccurredAt: now.Add(time.Hour), Category: "custom", Level: "info"}, "", "", false},
		{api.IssueBreadcrumb{OccurredAt: now, Category: "custom", Level: "info", Message: "nul\x00"}, "custom", "info", true},
	} {
		in := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", Message: "failed", Breadcrumbs: []api.IssueBreadcrumb{c.crumb}}
		got, _, _, err := Normalize(in, now, api.PlanPro.IssueLimits())
		if err != nil {
			t.Fatalf("%+v refused the event: %v", c.crumb, err)
		}
		if !c.kept {
			if len(got.Breadcrumbs) != 0 || got.BreadcrumbsDropped != 1 {
				t.Fatalf("%+v not dropped: %+v", c.crumb, got)
			}
			continue
		}
		if len(got.Breadcrumbs) != 1 || got.Breadcrumbs[0].Category != c.category || got.Breadcrumbs[0].Level != c.level || strings.ContainsRune(got.Breadcrumbs[0].Message, 0) {
			t.Fatalf("%+v normalized to %+v", c.crumb, got.Breadcrumbs)
		}
	}
	crumbs := make([]api.IssueBreadcrumb, 0, 20)
	for i := range 20 {
		crumbs = append(crumbs, api.IssueBreadcrumb{OccurredAt: now, Category: "log", Level: "info", Message: strings.Repeat("c", i+1)})
	}
	causes := make([]api.IssueCause, 0, api.IssueMaxCauses+3)
	for i := range api.IssueMaxCauses + 3 {
		causes = append(causes, api.IssueCause{ExceptionType: "Cause" + strings.Repeat("x", i), Message: "m"})
	}
	tags := map[string]string{}
	for _, key := range []string{"component", "operation", "feature_flag", "feature_variant", "dependency", "region", "job_type", "workflow", "state", "error_class", "release_channel", "runtime"} {
		tags[key] = "v"
	}
	in := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", Message: "failed", Breadcrumbs: crumbs, BreadcrumbsDropped: 1, Causes: causes, Tags: tags}
	got, _, _, err := Normalize(in, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatalf("oversized context refused the event: %v", err)
	}
	if len(got.Breadcrumbs) != api.IssueBreadcrumbsMax || got.Breadcrumbs[api.IssueBreadcrumbsMax-1].Message != strings.Repeat("c", 20) || got.BreadcrumbsDropped != 1+20-api.IssueBreadcrumbsMax {
		t.Fatalf("breadcrumbs not trimmed to the newest: %d dropped=%d", len(got.Breadcrumbs), got.BreadcrumbsDropped)
	}
	if len(got.Causes) != api.IssueMaxCauses || !got.CausesIncomplete || got.Causes[api.IssueMaxCauses-1].ExceptionType != causes[len(causes)-1].ExceptionType {
		t.Fatalf("causes not trimmed keeping the root: %+v", got.Causes)
	}
	if len(got.Tags) != len(tags) {
		t.Fatalf("allowed tags lost: %+v", got.Tags)
	}
}

func TestIssueTextReplacesNULBeforePersistence(t *testing.T) {
	now := time.Now().UTC()
	in := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Err\x00or", Message: "bad\x00message", StackTrace: "stack\x00trace", Route: "/route\x00x", RequestID: "req\x00id", FingerprintOverride: "fp\x00id", ErrorCode: "code\x00id", Frames: []api.IssueFrame{{File: "file\x00x", Function: "fn\x00x", InApp: true}}, Causes: []api.IssueCause{{ExceptionType: "Cause\x00Error", Message: "cause\x00message", Frames: []api.IssueFrame{{File: "cause\x00file"}}}}}
	event, _, title, err := Normalize(in, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(event)
	if err != nil || strings.Contains(string(raw), `\u0000`) || strings.ContainsRune(title, 0) {
		t.Fatalf("NUL reached persistence: %s %q %v", raw, title, err)
	}
	if event.Message != "bad\uFFFDmessage" || !strings.Contains(title, "bad\uFFFDmessage") {
		t.Fatalf("surrounding evidence was lost: %+v %q", event, title)
	}
}

func TestOTLPReportedContextUsesSameValidationAndStableRetryIdentity(t *testing.T) {
	now := time.Now().UTC()
	crumbs, _ := json.Marshal([]api.IssueBreadcrumb{{OccurredAt: now, Category: "workflow", Level: "info", Message: "starting charge"}})
	attrs := []map[string]any{}
	for key, value := range map[string]string{"exception.type": "Error", "exception.message": "failed", "gregale.issue.tag.component": "payments", "gregale.issue.tag.email": "private@example.com", "gregale.issue.breadcrumbs": string(crumbs), "gregale.issue.breadcrumbs_dropped": "2"} {
		attrs = append(attrs, map[string]any{"key": key, "value": map[string]string{"stringValue": value}})
	}
	raw, _ := json.Marshal(map[string]any{"resourceLogs": []any{map[string]any{"scopeLogs": []any{map[string]any{"logRecords": []any{map[string]any{"timeUnixNano": now.UnixNano(), "attributes": attrs}}}}}}})
	events, err := ExtractOTLP(raw, "logs")
	if err != nil || len(events) != 1 {
		t.Fatalf("extract: %v", err)
	}
	retry, err := ExtractOTLP(raw, "logs")
	if err != nil || retry[0].EventID != events[0].EventID {
		t.Fatal("unstable retry identity")
	}
	event, _, _, err := Normalize(events[0], now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(event.Tags) != 1 || event.Tags["component"] != "payments" || len(event.Breadcrumbs) != 1 || event.BreadcrumbsDropped != 2 {
		t.Fatalf("context: %+v", event)
	}
}

func TestReportedContextUTF8LimitsAfterRedaction(t *testing.T) {
	now := time.Now().UTC()
	in := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "Error", Message: "failed", Tags: map[string]string{"component": strings.Repeat("€", 100)}, Breadcrumbs: []api.IssueBreadcrumb{{OccurredAt: now, Category: "custom", Level: "info", Message: strings.Repeat("€", 100)}}}
	event, _, _, err := Normalize(in, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(event.Tags["component"]) > 128 || !utf8.ValidString(event.Tags["component"]) || len(event.Breadcrumbs[0].Message) > 256 || !utf8.ValidString(event.Breadcrumbs[0].Message) {
		t.Fatal("context byte or UTF-8 boundary exceeded")
	}
}
