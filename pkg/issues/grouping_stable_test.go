package issues

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/redact"
)

// Redaction rules added in the 2026-12-06 hunt (r139) scrub stored text but
// must not change fingerprints, or every existing issue whose message holds
// such a secret would split into a new issue after deploy.
func TestNewRedactionRulesKeepFingerprints(t *testing.T) {
	now := time.Now().UTC()
	limits := api.PlanHobby.IssueLimits()
	event := func(msg, typ string) api.IssueEvent {
		return api.IssueEvent{EventID: uuid.NewString(), OccurredAt: now, ExceptionType: typ, Message: msg, SourceKind: "exception"}
	}
	stored, fp, _, err := Normalize(event("connect postgres://app:pw1@db failed", "DBError"), now, limits)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored.Message, "pw1") {
		t.Fatalf("stored message kept the secret: %q", stored.Message)
	}
	// The grouping-stable redactor leaves URL credentials alone, as the
	// rules fingerprints were defined over did.
	if out, _ := redact.NewGroupingStable(1024).Apply("postgres://app:pw1@db"); !strings.Contains(out, "pw1") {
		t.Fatalf("grouping-stable redactor applied a new rule: %q", out)
	}
	legacy := event("connect postgres://app:pw1@db failed", "DBError")
	legacy.Message, _ = redact.NewGroupingStable(api.IssueMessageMaxBytes).Apply(legacy.Message)
	if _, want, _, err := normalize(legacy, now, limits, true); err != nil || want != fp {
		t.Fatalf("fingerprint %s, want the pre-change %s (%v)", fp, want, err)
	}
	// Control characters in the type are folded for display only.
	shown, fpNewline, _, err := Normalize(event("boom", "Bad\nType"), now, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, fpRaw, _, _ := normalize(event("boom", "Bad\nType"), now, limits, true); shown.ExceptionType != "Bad Type" || fpNewline != fpRaw {
		t.Fatalf("type %q, fingerprint %s want %s", shown.ExceptionType, fpNewline, fpRaw)
	}
}
