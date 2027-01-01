package agents_test

import (
	"os"
	"regexp"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// kindCheck matches sandbox_actions' kind CHECK in the schema dump.
var kindCheck = regexp.MustCompile(`CONSTRAINT (sandbox_actions_kind_v\d+_check) CHECK \(\(kind = ANY \(ARRAY\[([^\]]*)\]\)\)\)`)

// TestSandboxActionKindCheckTakesEveryKind holds the schema's kind CHECK to
// the action kinds apid admits. Two migrations once added a CHECK of the same
// name behind IF NOT EXISTS, so the second one's kind (extract) was refused
// by every database while each migration's own test passed.
func TestSandboxActionKindCheckTakesEveryKind(t *testing.T) {
	raw, err := os.ReadFile("../../../schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	checks := kindCheck.FindAllStringSubmatch(string(raw), -1)
	if len(checks) != 1 {
		t.Fatalf("schema.sql has %d sandbox_actions kind CHECKs, want 1", len(checks))
	}
	var inCheck []string
	for _, m := range regexp.MustCompile(`'([a-z_]+)'::text`).FindAllStringSubmatch(checks[0][2], -1) {
		inCheck = append(inCheck, m[1])
	}
	// request_rules is no posted kind but apid queues it for the live rules
	// route (ADR-20261214102716 §3), and browser_help_status is agentd's own
	// (ADR-20261223230500 §4), as is desktop_run_files (ADR-20261215080439
	// amendment 8).
	want := slices.Concat(api.SandboxBrowserActionKinds, api.SandboxDesktopActionKinds, api.SandboxExecActionKinds,
		[]string{api.SandboxBrowserActionRequestRules, api.SandboxBrowserActionHelpStatus,
			api.SandboxDesktopActionRunFiles})
	for _, kind := range want {
		if !slices.Contains(inCheck, kind) {
			t.Errorf("%s refuses action kind %q", checks[0][1], kind)
		}
	}
	for _, kind := range inCheck {
		if !slices.Contains(want, kind) {
			t.Errorf("%s takes %q, which is no action kind", checks[0][1], kind)
		}
	}
}
