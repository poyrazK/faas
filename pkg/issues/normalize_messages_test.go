package issues

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// Exception types and titles are one-line labels: a newline or tab in a
// reported type used to break the CLI table (Issues hunt r117).
func TestNormalizeFoldsControlCharactersInTypeAndTitle(t *testing.T) {
	now := time.Now().UTC()
	in := api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: "  Payment\nError\t<b>x</b>\r\n", Message: "line one\nline two"}
	got, _, title, err := Normalize(in, now, api.PlanPro.IssueLimits())
	if err != nil {
		t.Fatal(err)
	}
	if got.ExceptionType != "Payment Error <b>x</b>" {
		t.Fatalf("type %q", got.ExceptionType)
	}
	if title != "Payment Error <b>x</b>: line one line two" {
		t.Fatalf("title %q", title)
	}
	if got.Message != "line one\nline two" {
		t.Fatalf("message evidence changed: %q", got.Message)
	}
}

// Each occurred_at failure says what to fix (Issues hunt r117).
func TestNormalizeOccurredAtErrorsNameTheProblem(t *testing.T) {
	now := time.Now().UTC()
	limits := api.PlanHobby.IssueLimits()
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Time{}, "occurred_at is required"},
		{now.Add(time.Hour), "in the future; check the reporter's clock"},
		{now.AddDate(0, 0, -limits.RetentionDays-1), "older than the plan's 7-day issue retention"},
	} {
		_, _, _, err := Normalize(api.IssueEvent{EventID: uuid.NewString(), OccurredAt: c.at, ExceptionType: "Error"}, now, limits)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("occurred_at %v: %v, want %q", c.at, err, c.want)
		}
	}
}
